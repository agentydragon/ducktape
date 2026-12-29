package runtimeproxy

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/client/reference"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/recordstore"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/runtimeproxy/forwarding"
	"github.com/agentydragon/ducktape/agentplane/observability/grpctracing"
	"github.com/sethvargo/go-retry"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/types"
	toolscache "k8s.io/client-go/tools/cache"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// Row notices carry a name; Kubernetes children carry only the immutable UID.
type observerKey struct {
	name string
	uid  string
}

// runtimeObserver is one Environment's observer worker; done closes when the worker stops on its own.
type runtimeObserver struct {
	destination forwarding.Destination
	cancel      context.CancelFunc
	done        chan struct{}
}

// RunRuntimeObservers keeps one observer per reachable Environment Runtime, reconciling each Environment that
// RuntimeDiscoveryHandler or FollowEnvironmentRows enqueues against the Server's reader (in production the informer
// cache, with Environments from their rows), so no Kubernetes read repeats on a timer. Every replica observes
// independently; connection availability never chooses command queue ownership.
func (g *Server) RunRuntimeObservers(ctx context.Context) error {
	active := make(map[string]runtimeObserver)
	var workers sync.WaitGroup
	defer func() {
		for _, observer := range active {
			observer.cancel()
		}
		workers.Wait()
	}()
	go func() {
		<-ctx.Done()
		g.observerQueue.ShutDown()
	}()
	for {
		key, shutdown := g.observerQueue.Get()
		if shutdown {
			return ctx.Err()
		}
		if err := g.reconcileObserverKey(ctx, key, active, &workers); err != nil {
			slog.Warn("Environment Runtime observer reconcile failed", "environment", key, "error", err)
			g.observerQueue.AddRateLimited(key)
		} else {
			g.observerQueue.Forget(key)
		}
		g.observerQueue.Done(key)
	}
}

func (g *Server) reconcileObserverKey(ctx context.Context, key observerKey, active map[string]runtimeObserver, workers *sync.WaitGroup) error {
	if key.uid == "" {
		return g.reconcileObserver(ctx, key.name, active, workers)
	}
	readCtx, cancel := context.WithTimeout(ctx, g.config.ControlTiming.LivenessTimeout)
	defer cancel()
	row, err := g.environments.rows.GetByUID(readCtx, g.config.Namespace, key.uid)
	if errors.Is(err, recordstore.ErrNotFound) {
		// A delete can arrive after the row is gone. Only revisit the observer for that UID.
		for name, observer := range active {
			if observer.destination.Identity.Uid == key.uid {
				return g.reconcileObserver(ctx, name, active, workers)
			}
		}
		return nil
	}
	if err != nil {
		return err
	}
	return g.reconcileObserver(ctx, row.Name, active, workers)
}

// reconcileObserver starts, replaces or stops the named Environment's observer to match its current Environment Runtime.
// A verdict that the Environment has no reachable Environment Runtime stops the observer until the Environment's next event;
// a failed read is retried with backoff.
func (g *Server) reconcileObserver(ctx context.Context, name string, active map[string]runtimeObserver, workers *sync.WaitGroup) error {
	// A KubeVirt informer starts on its first read and blocks it until synced, so reads are bounded.
	readCtx, release := context.WithTimeout(ctx, g.config.ControlTiming.LivenessTimeout)
	defer release()
	var wanted *forwarding.Destination
	environment, err := g.environments.rows.Get(readCtx, client.ObjectKey{Namespace: g.config.Namespace, Name: name})
	switch {
	case errors.Is(err, recordstore.ErrNotFound):
	case err != nil:
		return fmt.Errorf("read Environment: %w", err)
	default:
		destination, err := g.runtimeDestination(readCtx, environment)
		if _, verdict := status.FromError(err); !verdict {
			return err
		}
		if err == nil {
			wanted = &destination
		}
	}
	if current, exists := active[name]; exists {
		select {
		case <-current.done:
		default:
			if wanted != nil && current.destination.Equal(*wanted) {
				return nil
			}
			current.cancel()
			// Complete the old worker before starting its successor: a delayed snapshot
			// from a canceled observer must not replace the new local connection.
			select {
			case <-current.done:
			case <-readCtx.Done():
				return readCtx.Err()
			}
		}
		delete(active, name)
	}
	if wanted == nil {
		return nil
	}
	destination := *wanted
	workerCtx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	active[name] = runtimeObserver{destination, cancel, done}
	workers.Add(1)
	go func() {
		defer workers.Done()
		defer close(done)
		defer cancel()
		_ = retry.Do(workerCtx, retry.NewConstant(time.Second), func(ctx context.Context) error {
			err := g.observeRuntime(ctx, destination)
			if err == nil || ctx.Err() != nil {
				return err
			}
			// Transport recovery does not wait for an Environment or Pod event.
			// Each attempt validates the current workload and learns its boot ID.
			slog.Warn("Environment Runtime observer reconnecting", "environment", destination.Identity.Name, "error", err)
			return retry.RetryableError(err)
		})
	}()
	return nil
}

// RuntimeDiscoveryHandler enqueues for RunRuntimeObservers the Environment an Environment Runtime Pod event's Pod is
// labelled with.
func (g *Server) RuntimeDiscoveryHandler() toolscache.ResourceEventHandler {
	enqueue := func(obj any) {
		if uid, ok := observedEnvironment(obj); ok {
			g.observerQueue.Add(observerKey{uid: uid})
		}
	}
	return toolscache.ResourceEventHandlerFuncs{
		AddFunc:    enqueue,
		UpdateFunc: func(_, obj any) { enqueue(obj) },
		DeleteFunc: enqueue,
	}
}

// FollowEnvironmentRows enqueues Environments for RunRuntimeObservers from their rows: every recorded Environment at the start,
// the Environment each change notice names, and every recorded Environment again after each LISTEN connection change, because
// notices sent meanwhile are lost. An Environment whose row went during such a gap needs none: its Environment Runtime Pod
// goes with it, and the Pod's informer event enqueues it.
func (g *Server) FollowEnvironmentRows(ctx context.Context, rows *recordstore.Store) error {
	reconnected, stop, err := rows.SubscribeNames(func(name types.NamespacedName) {
		if name.Namespace == g.config.Namespace {
			g.observerQueue.Add(observerKey{name: name.Name})
		}
	})
	if err != nil {
		return err
	}
	defer stop()
	for {
		backoff := retry.WithFullJitter(retry.WithCappedDuration(5*time.Second, retry.NewExponential(100*time.Millisecond)))
		if err := retry.Do(ctx, backoff, func(ctx context.Context) error {
			recorded, _, err := rows.ListPage(ctx, g.config.Namespace, "", 0)
			if err != nil {
				slog.Warn("Environment Runtime discovery could not list Environment rows", "error", err)
				return retry.RetryableError(err)
			}
			for _, environment := range recorded {
				g.observerQueue.Add(observerKey{name: environment.Name})
			}
			return nil
		}); err != nil {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-reconnected:
		}
	}
}

// observedEnvironment names the Environment an Environment Runtime Pod is labelled with; a Pod without the label concerns
// none.
func observedEnvironment(obj any) (string, bool) {
	if tombstone, ok := obj.(toolscache.DeletedFinalStateUnknown); ok {
		obj = tombstone.Obj
	}
	pod, ok := obj.(*corev1.Pod)
	if !ok {
		return "", false
	}
	uid := pod.Labels[reference.EnvironmentUIDLabel]
	return uid, uid != ""
}

func (g *Server) observeRuntime(ctx context.Context, destination forwarding.Destination) error {
	timing := g.config.ControlTiming
	creds, err := g.config.RunnerSecurity.ClientCredentials(destination.PeerURI)
	if err != nil {
		return err
	}
	conn, err := grpc.NewClient(destination.Target, grpctracing.ClientOptions(creds,
		grpc.WithNoProxy(),
		grpc.WithDisableRetry(),
	)...)
	if err != nil {
		return err
	}
	var connection *forwarding.Connection
	defer func() {
		if connection != nil {
			g.connections.remove(connection, status.Error(codes.Unavailable, "Environment Runtime observation ended"))
		}
		_ = conn.Close()
	}()
	return destination.Watch(ctx, conn, g.config.RunnerSecurity, timing.LivenessTimeout, true, func(watchCtx context.Context, c *forwarding.Connection) error {
		validateCtx, release := context.WithTimeout(ctx, timing.LivenessTimeout)
		defer release()
		if err := g.validateRuntimeDestination(validateCtx, destination); err != nil {
			return err
		}
		if connection == nil {
			// Publish the callable connection only after validating the workload and boot.
			connection = c
			g.connections.accept(c)
			span := trace.SpanFromContext(watchCtx)
			span.SetAttributes(attribute.String("environment.name", destination.Identity.Name), attribute.String("environment.uid", destination.Identity.Uid))
			span.AddEvent("runner.control.ready", trace.WithAttributes(
				attribute.String("environment.incarnation_uid", destination.PodUID),
				attribute.String("runtime.boot_id", c.BootID),
			))
		}
		return nil
	})
}
