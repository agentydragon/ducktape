package runtimeproxy

import (
	"context"
	"crypto/x509"
	"fmt"
	"log/slog"
	"maps"
	"net"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/sandboxreader"
	environmentpb "github.com/agentydragon/ducktape/agentplane/controlplane/environments/v1"
	environmentruntimepb "github.com/agentydragon/ducktape/agentplane/env/runtime/control/environmentruntimepb"
	executorpb "github.com/agentydragon/ducktape/agentplane/env/runtime/execution/executorpb"
	"github.com/agentydragon/ducktape/agentplane/grpc/streaming"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	"github.com/agentydragon/ducktape/agentplane/observability"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
)

// AssignmentObserverConfig bounds authenticated Runtime observations driven only by the
// controller-published assignment stream. It deliberately has no Kubernetes or record-store reader.
type AssignmentObserverConfig struct {
	RunnerSecurity    peertls.Security
	LivenessTimeout   time.Duration
	AssignmentTimeout time.Duration
	MaxReconnectDelay time.Duration
}

type assignmentWorker struct {
	assignment *environmentpb.RuntimeAssignment
	token      uint64
	cancel     context.CancelFunc
	done       chan struct{}
}

// AssignmentObserver observes the endpoints in EnvironmentService's complete assignment set.
type AssignmentObserver struct {
	config AssignmentObserverConfig

	mu          sync.Mutex
	changed     chan struct{}
	assignments map[string]*environmentpb.RuntimeAssignment
	live        map[string]*runtimeConnection
	workers     map[string]assignmentWorker
	expires     time.Time
	workerToken uint64
	// A complete snapshot omitting a UID withdraws it. Keep the generation floor
	// across omissions so reconnecting to an older replica cannot resurrect it.
	withdrawn map[string]uint64
	rejected  map[string]uint64
}

func NewAssignmentObserver(config AssignmentObserverConfig) (*AssignmentObserver, error) {
	if err := config.RunnerSecurity.Validate(); err != nil {
		return nil, fmt.Errorf("Runtime transport security: %w", err)
	}
	if config.RunnerSecurity.Mode != peertls.MutualTLS {
		return nil, fmt.Errorf("Runtime gateway observations require mutual TLS")
	}
	identity, err := config.RunnerSecurity.TLS.LocalIdentity(x509.ExtKeyUsageClientAuth)
	if err != nil {
		return nil, fmt.Errorf("Runtime client identity: %w", err)
	}
	if identity != peertls.RuntimeProxyURI {
		return nil, fmt.Errorf("Runtime client identity must be %q", peertls.RuntimeProxyURI)
	}
	if config.AssignmentTimeout <= 0 || config.LivenessTimeout <= 0 || config.MaxReconnectDelay <= 0 {
		return nil, fmt.Errorf("Runtime liveness timeout and reconnect delay must be positive")
	}
	return &AssignmentObserver{
		config: config, live: make(map[string]*runtimeConnection), assignments: make(map[string]*environmentpb.RuntimeAssignment),
		workers: make(map[string]assignmentWorker),
	}, nil
}

// Follow keeps the stream's assignment set, and the last complete set while disconnected. recv is the Recv method of
// WatchRuntimeAssignments. The stream opens with every assignment, then caught_up; a truncated opening is never
// applied. Later upserts and removals apply at once, and each caught_up renews the set's freshness.
// synced reports whether the stream applied a complete snapshot, the reset signal of [streaming.FollowSnapshotsUpTo].
// Runtime observers run under ctx, so pass the watch's parent context rather than the stream's.
func (o *AssignmentObserver) Follow(ctx context.Context, recv func() (*environmentpb.WatchRuntimeAssignmentsResponse, error)) (synced bool, err error) {
	view := make(map[string]*environmentpb.RuntimeAssignment)
	// CLEANUP(added 2026-12-24): Remove the snapshot case once no EnvironmentService replica sends
	// WatchRuntimeAssignments snapshot chunks. Such a replica sends the whole set before every caught_up, so on its
	// stream a caught_up after no chunk is an empty set.
	chunked, replacing := false, false
	deadline := time.Now().Add(o.config.AssignmentTimeout)
	for {
		frame, err := receiveAssignmentFrame(time.Until(deadline), recv)
		if err != nil {
			return synced, err
		}
		if !time.Now().Before(deadline) {
			return synced, status.Error(codes.DeadlineExceeded, "Runtime assignment snapshot timed out")
		}
		switch {
		case frame.GetSnapshot() != nil:
			if !replacing {
				view = make(map[string]*environmentpb.RuntimeAssignment)
				chunked, replacing = true, true
			}
			for _, assignment := range frame.GetSnapshot().GetAssignments() {
				if err := stageAssignment(view, assignment, true); err != nil {
					return synced, err
				}
			}
		case frame.GetUpsert() != nil:
			if chunked {
				return synced, status.Error(codes.InvalidArgument, "Runtime assignment upsert on a snapshot stream")
			}
			if err := stageAssignment(view, frame.GetUpsert(), !synced); err != nil {
				return synced, err
			}
			if synced {
				if err := o.replaceSnapshot(ctx, maps.Clone(view)); err != nil {
					return synced, err
				}
			}
		case frame.GetRemoved() != nil:
			uid := frame.GetRemoved().GetEnvironmentUid()
			if chunked || !synced || uid == "" {
				return synced, status.Error(codes.InvalidArgument, "unexpected Runtime assignment removal")
			}
			if view[uid] == nil {
				continue
			}
			delete(view, uid)
			if err := o.replaceSnapshot(ctx, maps.Clone(view)); err != nil {
				return synced, err
			}
		case frame.GetCaughtUp() != nil:
			if chunked && !replacing {
				view = make(map[string]*environmentpb.RuntimeAssignment)
			}
			replacing = false
			if err := o.replaceSnapshot(ctx, maps.Clone(view)); err != nil {
				return synced, err
			}
			synced = true
			deadline = time.Now().Add(o.config.AssignmentTimeout)
		default:
			return synced, status.Error(codes.InvalidArgument, "unexpected Runtime assignment frame")
		}
	}
}

// stageAssignment validates one received assignment and puts a copy into view. unique refuses a second copy of
// one Environment's assignment, as within the stream's opening set.
func stageAssignment(view map[string]*environmentpb.RuntimeAssignment, assignment *environmentpb.RuntimeAssignment, unique bool) error {
	if assignment == nil || assignment.GetEnvironmentUid() == "" || len(assignment.GetEnvironmentUid()) > 128 || assignment.GetGeneration() == 0 || unique && view[assignment.GetEnvironmentUid()] != nil {
		return status.Error(codes.InvalidArgument, "invalid Runtime assignment")
	}
	if view[assignment.GetEnvironmentUid()] == nil && len(view) >= 4096 {
		return status.Error(codes.ResourceExhausted, "Runtime assignment set exceeds its limit")
	}
	if len(assignment.GetIncarnationUid()) > 128 || len(assignment.GetHost()) > 500 || len(assignment.GetExpectedPeerUri()) > 512 || len(assignment.GetAcceptedBootId()) > 256 {
		return status.Error(codes.InvalidArgument, "Runtime assignment field exceeds its limit")
	}
	view[assignment.GetEnvironmentUid()] = proto.Clone(assignment).(*environmentpb.RuntimeAssignment)
	return nil
}

// Synchronized remains true across brief outages, bounded by the last complete snapshot.
func (o *AssignmentObserver) Synchronized() bool {
	o.mu.Lock()
	defer o.mu.Unlock()
	return time.Now().Before(o.expires)
}

// Close fences callbacks, cancels each observer and waits for its stream to end.
func (o *AssignmentObserver) Close() {
	o.mu.Lock()
	workers := make([]assignmentWorker, 0, len(o.workers))
	for uid, worker := range o.workers {
		delete(o.workers, uid)
		worker.cancel()
		workers = append(workers, worker)
	}
	o.expires = time.Time{}
	o.mu.Unlock()
	for _, worker := range workers {
		<-worker.done
	}
}

func (o *AssignmentObserver) replaceSnapshot(ctx context.Context, assignments map[string]*environmentpb.RuntimeAssignment) error {
	o.mu.Lock()
	// Validate the whole replacement before changing freshness or stopping any worker.
	for uid, next := range assignments {
		prev := o.assignments[uid]
		if next.Generation <= o.withdrawn[uid] || prev != nil && (next.Generation < prev.Generation || next.Generation == prev.Generation && !proto.Equal(next, prev)) {
			o.mu.Unlock()
			return status.Error(codes.FailedPrecondition, "Runtime assignment generation regressed or conflicted")
		}
	}
	for uid, prev := range o.assignments {
		if assignments[uid] == nil {
			if o.withdrawn == nil {
				o.withdrawn = make(map[string]uint64)
			}
			o.withdrawn[uid] = prev.Generation
		}
	}
	for uid := range assignments {
		delete(o.withdrawn, uid)
	}
	var stopping []assignmentWorker
	for uid, worker := range o.workers {
		// An admission-only transition must not cancel a held session.
		next := assignments[uid]
		// Accepting the observed boot must not tear down the controller's
		// evidence stream or readiness will flap on every assignment refresh.
		if live := o.live[uid]; live != nil && matchesEndpoint(next, live.destination) && next.AcceptedBootId == live.bootID {
			worker.assignment = next
			o.workers[uid] = worker
			continue
		}
		if sameRuntime(worker.assignment, next) {
			continue
		}
		worker.cancel()
		delete(o.workers, uid)
		stopping = append(stopping, worker)
	}
	o.assignments = assignments
	if o.changed != nil {
		close(o.changed)
		o.changed = nil
	}
	o.expires = time.Now().Add(o.config.AssignmentTimeout)
	o.mu.Unlock()

	for _, worker := range stopping {
		select {
		case <-worker.done:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}

	o.mu.Lock()
	defer o.mu.Unlock()
	for uid, assignment := range assignments {
		if !assignmentCanBeObserved(assignment) {
			continue
		}
		if _, active := o.workers[uid]; active {
			continue
		}
		o.workerToken++
		token := o.workerToken
		workerCtx, cancel := context.WithCancel(ctx)
		worker := assignmentWorker{assignment: assignment, token: token, cancel: cancel, done: make(chan struct{})}
		o.workers[uid] = worker
		go o.runWorker(workerCtx, uid, worker)
	}
	return nil
}

func assignmentCanBeObserved(assignment *environmentpb.RuntimeAssignment) bool {
	if assignment.GetIncarnationUid() == "" || assignment.GetHost() == "" || assignment.GetPort() == 0 || assignment.GetPort() > 65535 || assignment.GetExpectedPeerUri() == "" {
		return false
	}
	if strings.TrimSpace(assignment.GetHost()) != assignment.GetHost() || strings.ContainsAny(assignment.GetHost(), "\t\r\n /\\\x00") {
		return false
	}
	switch assignment.GetAdmission() {
	case environmentpb.RuntimeAdmission_RUNTIME_ADMISSION_OBSERVE_ONLY,
		environmentpb.RuntimeAdmission_RUNTIME_ADMISSION_SERVING,
		environmentpb.RuntimeAdmission_RUNTIME_ADMISSION_DRAINING:
		return true
	default:
		return false
	}
}

func (o *AssignmentObserver) runWorker(ctx context.Context, uid string, worker assignmentWorker) {
	defer close(worker.done)
	_ = streaming.FollowSnapshotsUpTo(ctx, o.config.MaxReconnectDelay, func(stream context.Context) (bool, error) {
		return o.observe(stream, worker.assignment, worker.token)
	}, func(err error) {
		slog.WarnContext(ctx, "Runtime gateway observation of Environment Runtime ended, reconnecting",
			"environment_uid", uid, "environment", worker.assignment.GetEnvironmentName(), "error", err)
	})
}

// observe follows one Runtime's state stream. connected reports whether the Runtime authenticated and
// became routable, the reset signal of [streaming.FollowSnapshotsUpTo].
func (o *AssignmentObserver) observe(ctx context.Context, assignment *environmentpb.RuntimeAssignment, token uint64) (connected bool, err error) {
	target := net.JoinHostPort(assignment.GetHost(), strconv.Itoa(int(assignment.GetPort())))
	credentials, err := o.config.RunnerSecurity.ClientCredentials(assignment.GetExpectedPeerUri())
	if err != nil {
		return false, status.Error(codes.Unauthenticated, "Runtime peer identity is invalid")
	}
	conn, err := grpc.NewClient("passthrough:///"+target, observability.GRPCClientOptions(credentials,
		grpc.WithNoProxy(), grpc.WithDisableRetry())...)
	if err != nil {
		return false, err
	}
	defer conn.Close()
	watch, err := environmentruntimepb.NewEnvironmentRuntimeClient(conn).WatchState(ctx, &environmentruntimepb.WatchStateRequest{
		EnvironmentUid: assignment.GetEnvironmentUid(), IncarnationUid: assignment.GetIncarnationUid(),
	})
	if err != nil {
		return false, err
	}
	var live *runtimeConnection
	defer func() {
		if live != nil {
			o.mu.Lock()
			delete(o.live, assignment.EnvironmentUid)
			o.mu.Unlock()
			live.end(status.Error(codes.Unavailable, "Runtime observation ended"))
		}
	}()
	var observedBootID string
	err = streaming.ReceiveWithHeartbeat(ctx, o.config.LivenessTimeout,
		status.Error(codes.Unavailable, "Environment Runtime state timed out"), watch.Recv, nil,
		func(response *environmentruntimepb.WatchStateResponse) error {
			if err := o.config.RunnerSecurity.AuthorizePeer(watch.Context(), assignment.GetExpectedPeerUri()); err != nil {
				return status.Error(codes.Unauthenticated, "Environment Runtime certificate is no longer valid")
			}
			if response.GetEnvironmentRuntimeBootId() == "" || response.GetEnvironmentUid() != assignment.GetEnvironmentUid() || response.GetIncarnationUid() != assignment.GetIncarnationUid() {
				return status.Error(codes.InvalidArgument, "Environment Runtime state has invalid identity")
			}
			if observedBootID != "" && observedBootID != response.GetEnvironmentRuntimeBootId() {
				return status.Error(codes.Aborted, "Environment Runtime boot changed")
			}
			observedBootID = response.GetEnvironmentRuntimeBootId()
			o.mu.Lock()
			defer o.mu.Unlock()
			uid := assignment.EnvironmentUid
			if o.workers[uid].token != token {
				return status.Error(codes.Aborted, "Runtime assignment changed")
			}
			if live == nil {
				dest := runtimeDestination{identity: &sandboxreader.Identity{Uid: uid, Name: assignment.EnvironmentName}, podUID: assignment.IncarnationUid, peerURI: assignment.ExpectedPeerUri, target: target}
				live = authenticatedConnection(conn, dest, observedBootID, nil)
				o.live[uid] = live
			}
			return nil
		})
	return live != nil, err
}

func sameRuntime(a, b *environmentpb.RuntimeAssignment) bool {
	return assignmentCanBeObserved(b) && a.EnvironmentUid == b.EnvironmentUid && a.EnvironmentName == b.EnvironmentName && a.IncarnationUid == b.IncarnationUid && a.ExpectedPeerUri == b.ExpectedPeerUri && a.Host == b.Host && a.Port == b.Port && a.AcceptedBootId == b.AcceptedBootId
}

// Admission and snapshot replacement share one lock. A disconnect never extends freshness.
func (o *AssignmentObserver) admit(uid, expected string, held bool) (*runtimeConnection, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.admitLocked(uid, expected, held)
}

func (o *AssignmentObserver) admitLifecycle(req *environmentruntimepb.LifecycleFence) (*runtimeConnection, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	c, err := o.admitLocked(req.EnvironmentUid, req.IncarnationUid, true)
	if err != nil {
		return nil, err
	}
	a := o.assignments[req.EnvironmentUid]
	if a.Admission != environmentpb.RuntimeAdmission_RUNTIME_ADMISSION_DRAINING ||
		a.Generation != req.AssignmentGeneration || a.AcceptedBootId != req.AcceptedBootId {
		return nil, status.Error(codes.Aborted, "Runtime draining assignment changed")
	}
	return c, nil
}

func (o *AssignmentObserver) admitLocked(uid, expected string, held bool) (*runtimeConnection, error) {
	a := o.assignments[uid]
	c := o.live[uid]
	reason := ""
	switch {
	case !time.Now().Before(o.expires):
		reason = "expired"
	case a == nil || a.EnvironmentUid != uid:
		reason = "unassigned"
	case a.Admission != environmentpb.RuntimeAdmission_RUNTIME_ADMISSION_SERVING && !(held && a.Admission == environmentpb.RuntimeAdmission_RUNTIME_ADMISSION_DRAINING):
		reason = "admission"
	case c == nil:
		reason = "disconnected"
	case !matchesEndpoint(a, c.destination) || a.AcceptedBootId != c.bootID:
		reason = "identity"
	case expected != "" && expected != c.podUID:
		reason = "incarnation"
	}
	if reason != "" {
		if o.rejected == nil {
			o.rejected = make(map[string]uint64)
		}
		o.rejected[reason]++
		if reason == "incarnation" {
			return nil, status.Error(codes.Aborted, "Runtime incarnation changed")
		}
		return nil, environmentUnavailable(executorpb.ExecutionEnvironmentFailure_STATE_CONTROL_ROUTE_UNAVAILABLE)
	}
	return c, nil
}

func receiveAssignmentFrame(timeout time.Duration, recv func() (*environmentpb.WatchRuntimeAssignmentsResponse, error)) (*environmentpb.WatchRuntimeAssignmentsResponse, error) {
	type result struct {
		frame *environmentpb.WatchRuntimeAssignmentsResponse
		err   error
	}
	received := make(chan result, 1)
	go func() {
		frame, err := recv()
		received <- result{frame: frame, err: err}
	}()
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case result := <-received:
		return result.frame, result.err
	case <-timer.C:
		return nil, status.Error(codes.DeadlineExceeded, "Runtime assignment watch stopped delivering frames")
	}
}

func matchesEndpoint(a *environmentpb.RuntimeAssignment, d runtimeDestination) bool {
	return a != nil && a.EnvironmentUid == d.identity.Uid && a.EnvironmentName == d.identity.Name &&
		a.IncarnationUid != "" && a.IncarnationUid == d.podUID && a.ExpectedPeerUri != "" && a.ExpectedPeerUri == d.peerURI &&
		net.JoinHostPort(a.Host, strconv.Itoa(int(a.Port))) == d.target
}

// Stats returns a consistent view for the gateway metrics endpoint.
func (o *AssignmentObserver) Stats() (age time.Duration, connected int, rejected map[string]uint64) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if !o.expires.IsZero() {
		age = time.Since(o.expires.Add(-o.config.AssignmentTimeout))
	}
	return age, len(o.live), maps.Clone(o.rejected)
}

// waitForDrain covers the gap between the committed status write and delivery
// of its complete snapshot. Never wait for an older route to reappear.
func (o *AssignmentObserver) waitForDrain(ctx context.Context, uid string, generation uint64) error {
	for {
		o.mu.Lock()
		a := o.assignments[uid]
		if a == nil || a.Generation >= generation || !time.Now().Before(o.expires) {
			o.mu.Unlock()
			return ctx.Err()
		}
		if o.changed == nil {
			o.changed = make(chan struct{})
		}
		changed := o.changed
		o.mu.Unlock()
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-changed:
		}
	}
}

// A controller can observe before admission. Its own authenticated binding
// supplies the boot; the gateway cannot choose another endpoint or boot.
func (o *AssignmentObserver) boundRuntime(req *environmentruntimepb.ObserveBoundRuntimeRequest) (*runtimeConnection, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	a := o.assignments[req.EnvironmentUid]
	c := o.live[req.EnvironmentUid]
	if !time.Now().Before(o.expires) || c == nil || !matchesEndpoint(a, c.destination) ||
		a.Host != req.Host || a.ExpectedPeerUri != req.ExpectedPeerUri || a.IncarnationUid != req.IncarnationUid ||
		a.EnvironmentUid != req.EnvironmentUid || req.BootId == "" || c.bootID != req.BootId {
		return nil, status.Error(codes.Unavailable, "bound Runtime is not currently observed")
	}
	return c, nil
}

func (p *gatewayLifecycle) Observe(req *environmentruntimepb.ObserveBoundRuntimeRequest, stream grpc.ServerStreamingServer[environmentruntimepb.WatchStateResponse]) error {
	o := p.gateway.observer
	c, err := o.boundRuntime(req)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithCancel(stream.Context())
	defer cancel()
	watch, err := c.runtime.WatchState(ctx, &environmentruntimepb.WatchStateRequest{
		EnvironmentUid: req.EnvironmentUid, IncarnationUid: req.IncarnationUid,
	})
	if err != nil {
		return err
	}
	return streaming.ReceiveWithHeartbeat(ctx, p.gateway.timeout, status.Error(codes.Unavailable, "Runtime observation timed out"),
		watch.Recv, nil, func(frame *environmentruntimepb.WatchStateResponse) error {
			current, err := o.boundRuntime(req)
			if err != nil {
				return err
			}
			if current != c || frame.GetEnvironmentUid() != req.EnvironmentUid || frame.GetIncarnationUid() != req.IncarnationUid ||
				frame.GetEnvironmentRuntimeBootId() != req.BootId || frame.GetFacts() == nil {
				return status.Error(codes.Aborted, "Runtime observation changed")
			}
			return stream.Send(frame)
		})
}
