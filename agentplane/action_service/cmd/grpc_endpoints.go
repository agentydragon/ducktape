package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/agentydragon/ducktape/agentplane/action_service/api/action_servicepb"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/admission/catalog"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/serviceexec"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/store"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/worker"
	"github.com/agentydragon/ducktape/agentplane/grpc/discovery"
	"github.com/agentydragon/ducktape/agentplane/proto/actionpb"
	"github.com/sethvargo/go-retry"
	"golang.org/x/sync/singleflight"
	"google.golang.org/grpc"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
)

// grpcEndpoint publishes each service of one `grpc_actions` endpoint that carries `(agentplane.proto.action_group)` as
// an Action group offered under both profiles. Each refresh lists the endpoint's services and publishes the ones it
// has not yet. A published group stays in the catalog; its schema cache withdraws its Actions while its service does
// not answer.
type grpcEndpoint struct {
	name        string
	c           config
	reflection  grpc.ClientConnInterface
	connections serviceexec.Connections
	timeout     time.Duration
	routes      *endpointRoutes
	// flight runs one discovery at a time, so only discover reads and writes published.
	flight    singleflight.Group
	published map[protoreflect.FullName]bool
}

func newGRPCEndpoint(c config, name string, timeout time.Duration, reflection grpc.ClientConnInterface, connections serviceexec.Connections, routes *endpointRoutes) *grpcEndpoint {
	routes.expect(name)
	return &grpcEndpoint{
		name: name, c: c, reflection: reflection, connections: connections, timeout: timeout, routes: routes,
		published: map[protoreflect.FullName]bool{},
	}
}

// refresh is the endpoint's catalog source. Concurrent callers share one discovery, which outlives a caller that
// goes away.
func (e *grpcEndpoint) refresh(ctx context.Context) {
	_, _, _ = e.flight.Do("", func() (any, error) {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), e.timeout)
		defer cancel()
		e.discover(ctx)
		return nil, nil
	})
}

func (e *grpcEndpoint) discover(ctx context.Context) {
	names, err := discovery.ListServices(ctx, e.reflection)
	if err != nil {
		slog.WarnContext(ctx, "gRPC endpoint discovery failed", "endpoint", e.name, "error", err)
		return
	}
	for _, name := range names {
		if e.published[name] {
			continue
		}
		// A service that is not an Action group yet is listed again next time: a rollout can annotate it.
		published, err := e.publish(ctx, name)
		if err != nil {
			slog.WarnContext(ctx, "gRPC service not published as an Action group", "endpoint", e.name, "service", name, "error", err)
		}
		e.published[name] = published
	}
	e.routes.answered(e.name)
}

// publish adds the service's group to the catalog and routes its Actions, if the service is an Action group.
func (e *grpcEndpoint) publish(ctx context.Context, name protoreflect.FullName) (bool, error) {
	files, err := discovery.Files(ctx, e.reflection, name)
	if err != nil {
		return false, err
	}
	service, err := discovery.Resolve(files, name)
	if err != nil {
		return false, err
	}
	options := service.Options()
	key := proto.GetExtension(options, actionpb.E_ActionGroup).(string)
	if key == "" {
		return false, nil
	}
	// A reflected group's direct tools are named `<group>__<action>`.
	if !catalog.IsKey(key) || strings.Contains(key, "__") {
		return false, fmt.Errorf("invalid action_group %q", key)
	}
	title := proto.GetExtension(options, actionpb.E_ActionGroupTitle).(string)
	description := proto.GetExtension(options, actionpb.E_ActionGroupDescription).(string)
	if title == "" || description == "" {
		return false, errors.New("an Action group needs action_group_title and action_group_description")
	}
	actions := e.c.settings.GetGrpcActions()
	group := &catalog.Group{
		Title:       title,
		Description: description,
		Executor: catalog.ServiceBinding{
			Kind:        action_servicepb.ExecutorKind_EXECUTOR_KIND_GRPC,
			Description: fmt.Sprintf("Calls %s under the authority each Action selects.", name),
		},
		Available:        true,
		CallerProfileID:  actions.GetCallerProfileId(),
		ServiceProfileID: actions.GetServiceProfileId(),
	}
	compile := func(descriptor protoreflect.ServiceDescriptor) (*serviceexec.Group, error) {
		handlers := serviceexec.NewGroup(e.connections)
		return handlers, handlers.AddUnaryMethods(descriptor, key, e.c.argumentPatternBudget())
	}
	cache := reflectedSchemaCache(e.c, key, group, name, compile, e.timeout, e.reflection)
	group.Discover = cache.discover
	if err := e.c.actionGroups.Add(key, group); err != nil {
		return false, err
	}
	e.routes.add(key, cache)
	return true, nil
}

// endpointRoutes is the executor of each group the endpoints have published. Until every endpoint has answered once, a
// group none has published may still be one of theirs.
type endpointRoutes struct {
	mu      sync.RWMutex
	byGroup map[string]*schemaCache
	// unanswered are the endpoints that have not listed their services yet.
	unanswered map[string]bool
}

func newEndpointRoutes() *endpointRoutes {
	return &endpointRoutes{byGroup: map[string]*schemaCache{}, unanswered: map[string]bool{}}
}

func (r *endpointRoutes) expect(endpoint string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.unanswered[endpoint] = true
}

func (r *endpointRoutes) answered(endpoint string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.unanswered, endpoint)
}

func (r *endpointRoutes) add(group string, executor *schemaCache) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.byGroup[group] = executor
}

// route is the published group's executor; pending is whether an unpublished group may still be published. Nil
// routes publish nothing.
func (r *endpointRoutes) route(group string) (executor *schemaCache, pending bool) {
	if r == nil {
		return nil, false
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.byGroup[group], len(r.unanswered) > 0
}

var errUnanswered = errors.New("a gRPC endpoint has not listed its services")

// publishOnceAnswered refreshes the catalog until every endpoint has listed its services, so that requests waiting for
// one of their groups run without a catalog read to prompt it.
func (r *endpointRoutes) publishOnceAnswered(ctx context.Context, groups *catalog.Catalog) {
	_ = retry.Do(ctx, retry.WithCappedDuration(30*time.Second, retry.NewExponential(time.Second)), func(ctx context.Context) error {
		groups.Refresh(ctx)
		if _, pending := r.route(""); pending {
			return retry.RetryableError(errUnanswered)
		}
		return nil
	})
}

// grpcEndpoints dials each grpc_actions endpoint and makes it a source of c's catalog. The Action Service's own SVID
// reads reflection and makes ACTION_SERVICE calls on one connection; CALLER_IDENTITY calls carry the delegation
// envelope on another.
func grpcEndpoints(c config) (*endpointRoutes, func(), error) {
	routes := newEndpointRoutes()
	var conns []*grpc.ClientConn
	closeAll := func() {
		for _, conn := range conns {
			conn.Close()
		}
	}
	endpoints := c.settings.GetGrpcActions().GetEndpoints()
	for _, name := range slices.Sorted(maps.Keys(endpoints)) {
		peer := endpoints[name]
		service, err := dial(peer)
		if err != nil {
			closeAll()
			return nil, nil, fmt.Errorf("gRPC endpoint %s: %w", name, err)
		}
		conns = append(conns, service)
		delegated, err := dialDelegated(peer)
		if err != nil {
			closeAll()
			return nil, nil, fmt.Errorf("gRPC endpoint %s: %w", name, err)
		}
		conns = append(conns, delegated)
		connections := serviceexec.Connections{Delegated: delegated, Service: service}
		endpoint := newGRPCEndpoint(c, name, requestTimeout(peer), service, connections, routes)
		c.actionGroups.AddSource(endpoint.refresh)
	}
	return routes, closeAll, nil
}

// awaitingEndpoints holds a request whose group may belong to an endpoint that has not answered yet: Route reports it
// not ready, so the worker waits instead of running it.
type awaitingEndpoints struct{}

func (awaitingEndpoints) Execute(context.Context, store.ExecutionRequest, *worker.Lease) (store.ExecutionOutcome, error) {
	return worker.Failed(action_servicepb.ExecutionErrorKind_EXECUTION_ERROR_KIND_SOURCE_UNAVAILABLE, "the Action group's endpoint has not answered"), nil
}
