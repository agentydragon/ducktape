package runtimeproxy

import (
	"context"
	"crypto/x509"
	"fmt"
	"net"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	environmentruntimepb "github.com/agentydragon/ducktape/agentplane/env/runtime/control/environmentruntimepb"
	executorpb "github.com/agentydragon/ducktape/agentplane/env/runtime/execution/executorpb"
	"github.com/agentydragon/ducktape/agentplane/environments/internal/sandboxreader"
	environmentpb "github.com/agentydragon/ducktape/agentplane/environments/v1"
	"github.com/agentydragon/ducktape/agentplane/grpc/streaming"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	"github.com/agentydragon/ducktape/agentplane/observability"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"
)

// AssignmentObserverConfig bounds authenticated Runtime observations driven only by the
// controller-published assignment stream. It deliberately has no Kubernetes or record-store reader.
type AssignmentObserverConfig struct {
	RunnerSecurity  peertls.Security
	LivenessTimeout time.Duration
	ReconnectDelay  time.Duration
}

type assignmentWorker struct {
	assignment *environmentpb.RuntimeAssignment
	token      uint64
	cancel     context.CancelFunc
	done       chan struct{}
}

// AssignmentObserver observes the endpoints in complete EnvironmentService snapshots. Reports
// are diagnostic evidence only; assignment admission and incarnation binding remain controller-owned.
type AssignmentObserver struct {
	config AssignmentObserverConfig

	mu            sync.Mutex
	assignments   map[string]*environmentpb.RuntimeAssignment
	observations  map[string]*environmentpb.RuntimeObservation
	live          map[string]*runtimeConnection
	workers       map[string]assignmentWorker
	synchronized  bool
	workerToken   uint64
	connectionGen uint64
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
	if config.LivenessTimeout <= 0 || config.ReconnectDelay <= 0 {
		return nil, fmt.Errorf("Runtime liveness timeout and reconnect delay must be positive")
	}
	return &AssignmentObserver{
		config: config, live: make(map[string]*runtimeConnection), assignments: make(map[string]*environmentpb.RuntimeAssignment),
		observations: make(map[string]*environmentpb.RuntimeObservation), workers: make(map[string]assignmentWorker),
	}, nil
}

// Follow stages full replacement snapshots and keeps the last complete set while disconnected.
// recv is the Recv method of WatchRuntimeAssignments. A failed or truncated snapshot is never applied.
func (o *AssignmentObserver) Follow(ctx context.Context, recv func() (*environmentpb.WatchRuntimeAssignmentsResponse, error)) error {
	defer func() {
		o.mu.Lock()
		o.synchronized = false
		o.mu.Unlock()
	}()

	staged := make(map[string]*environmentpb.RuntimeAssignment)
	deadline := time.Now().Add(o.config.LivenessTimeout)
	for {
		frame, err := receiveAssignmentFrame(time.Until(deadline), recv)
		if err != nil {
			return err
		}
		if !time.Now().Before(deadline) {
			return status.Error(codes.DeadlineExceeded, "Runtime assignment snapshot timed out")
		}
		switch {
		case frame.GetSnapshot() != nil:
			for _, assignment := range frame.GetSnapshot().GetAssignments() {
				if assignment == nil || assignment.GetEnvironmentUid() == "" || len(assignment.GetEnvironmentUid()) > 128 || assignment.GetGeneration() == 0 || staged[assignment.GetEnvironmentUid()] != nil {
					return status.Error(codes.InvalidArgument, "invalid Runtime assignment snapshot")
				}
				if len(staged) >= 4096 {
					return status.Error(codes.ResourceExhausted, "Runtime assignment snapshot exceeds its limit")
				}
				if len(assignment.GetIncarnationUid()) > 128 || len(assignment.GetHost()) > 500 || len(assignment.GetExpectedPeerUri()) > 512 || len(assignment.GetAcceptedBootId()) > 256 {
					return status.Error(codes.InvalidArgument, "Runtime assignment field exceeds its limit")
				}
				staged[assignment.GetEnvironmentUid()] = proto.Clone(assignment).(*environmentpb.RuntimeAssignment)
			}
		case frame.GetSnapshotComplete() != nil:
			if err := o.replaceSnapshot(ctx, staged); err != nil {
				return err
			}
			deadline = time.Now().Add(o.config.LivenessTimeout)
			staged = make(map[string]*environmentpb.RuntimeAssignment)
		default:
			return status.Error(codes.InvalidArgument, "unexpected Runtime assignment frame")
		}
	}
}

// Report returns the full current observation set for one authenticated report stream.
func (o *AssignmentObserver) Report(replicaID, version string, streamGeneration uint64) *environmentpb.RuntimeReport {
	o.mu.Lock()
	defer o.mu.Unlock()

	assignments := make([]string, 0, len(o.assignments))
	for uid := range o.assignments {
		assignments = append(assignments, uid)
	}
	sort.Strings(assignments)
	report := &environmentpb.RuntimeReport{
		ReplicaId: replicaID, Version: version, StreamGeneration: streamGeneration, Synchronized: o.synchronized,
		Observations: make([]*environmentpb.RuntimeObservation, 0, len(assignments)),
	}
	for _, uid := range assignments {
		observation := o.observations[uid]
		if observation == nil {
			observation = unavailableObservation(o.assignments[uid])
		}
		report.Observations = append(report.Observations, proto.Clone(observation).(*environmentpb.RuntimeObservation))
	}
	return report
}

func (o *AssignmentObserver) Synchronized() bool {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.synchronized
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
	o.synchronized = false
	o.mu.Unlock()
	for _, worker := range workers {
		<-worker.done
	}
}

func (o *AssignmentObserver) replaceSnapshot(ctx context.Context, assignments map[string]*environmentpb.RuntimeAssignment) error {
	o.mu.Lock()
	var stopping []assignmentWorker
	for uid, worker := range o.workers {
		// An admission-only transition must not cancel a held session.
		if next := assignments[uid]; sameRuntime(worker.assignment, next) {
			o.observations[uid].AssignmentGeneration = next.Generation
			continue
		}
		worker.cancel()
		delete(o.workers, uid)
		stopping = append(stopping, worker)
	}
	o.assignments = assignments
	o.synchronized = true
	for uid := range o.observations {
		if assignments[uid] == nil {
			delete(o.observations, uid)
		}
	}
	for uid, assignment := range assignments {
		if _, active := o.workers[uid]; active {
			continue
		}
		o.observations[uid] = unavailableObservation(assignment)
	}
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

func unavailableObservation(assignment *environmentpb.RuntimeAssignment) *environmentpb.RuntimeObservation {
	observation := &environmentpb.RuntimeObservation{
		EnvironmentUid: assignment.GetEnvironmentUid(), AssignmentGeneration: assignment.GetGeneration(),
		State: environmentpb.RuntimeConnectionState_RUNTIME_CONNECTION_STATE_UNAVAILABLE,
	}
	if assignmentCanBeObserved(assignment) {
		observation.IncarnationUid = assignment.GetIncarnationUid()
		observation.Endpoint = net.JoinHostPort(assignment.GetHost(), strconv.Itoa(int(assignment.GetPort())))
		observation.PeerUri = assignment.GetExpectedPeerUri()
	}
	return observation
}

func (o *AssignmentObserver) runWorker(ctx context.Context, uid string, worker assignmentWorker) {
	defer close(worker.done)
	for ctx.Err() == nil {
		connectionGeneration := o.nextConnectionGeneration()
		observation := unavailableObservation(worker.assignment)
		observation.ConnectionGeneration = connectionGeneration
		o.setObservation(uid, worker.token, observation)
		err := o.observe(ctx, worker.assignment, worker.token, connectionGeneration)
		if ctx.Err() != nil {
			return
		}
		observation = unavailableObservation(worker.assignment)
		observation.ConnectionGeneration = connectionGeneration
		if err != nil {
			observation.State = observationErrorState(err)
		}
		o.setObservation(uid, worker.token, observation)
		timer := time.NewTimer(o.config.ReconnectDelay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
	}
}

func (o *AssignmentObserver) observe(ctx context.Context, assignment *environmentpb.RuntimeAssignment, token, connectionGeneration uint64) error {
	target := net.JoinHostPort(assignment.GetHost(), strconv.Itoa(int(assignment.GetPort())))
	credentials, err := o.config.RunnerSecurity.ClientCredentials(assignment.GetExpectedPeerUri())
	if err != nil {
		return status.Error(codes.Unauthenticated, "Runtime peer identity is invalid")
	}
	conn, err := grpc.NewClient("passthrough:///"+target, observability.GRPCClientOptions(credentials,
		grpc.WithNoProxy(), grpc.WithDisableRetry())...)
	if err != nil {
		return err
	}
	defer conn.Close()
	watch, err := environmentruntimepb.NewEnvironmentRuntimeClient(conn).WatchState(ctx, &environmentruntimepb.WatchStateRequest{
		SandboxUid: assignment.GetEnvironmentUid(), IncarnationUid: assignment.GetIncarnationUid(),
	})
	if err != nil {
		return err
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
	return streaming.ReceiveWithHeartbeat(ctx, o.config.LivenessTimeout,
		status.Error(codes.Unavailable, "Environment Runtime state timed out"), watch.Recv, nil,
		func(response *environmentruntimepb.WatchStateResponse) error {
			if err := o.config.RunnerSecurity.AuthorizePeer(watch.Context(), assignment.GetExpectedPeerUri()); err != nil {
				return status.Error(codes.Unauthenticated, "Environment Runtime certificate is no longer valid")
			}
			if response.GetEnvironmentRuntimeBootId() == "" || response.GetSandboxUid() != assignment.GetEnvironmentUid() || response.GetIncarnationUid() != assignment.GetIncarnationUid() {
				return status.Error(codes.InvalidArgument, "Environment Runtime state has invalid identity")
			}
			if observedBootID != "" && observedBootID != response.GetEnvironmentRuntimeBootId() {
				return status.Error(codes.Aborted, "Environment Runtime boot changed")
			}
			observedBootID = response.GetEnvironmentRuntimeBootId()
			observation := unavailableObservation(assignment)
			observation.ConnectionGeneration = connectionGeneration
			observation.BootId = observedBootID
			observation.LastContact = timestamppb.Now()
			observation.State = environmentpb.RuntimeConnectionState_RUNTIME_CONNECTION_STATE_CONNECTED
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
			observation.AssignmentGeneration = o.assignments[uid].Generation
			o.observations[uid] = observation
			return nil
		})
}

func observationErrorState(err error) environmentpb.RuntimeConnectionState {
	switch status.Code(err) {
	case codes.Unauthenticated, codes.PermissionDenied:
		return environmentpb.RuntimeConnectionState_RUNTIME_CONNECTION_STATE_AUTHENTICATION_FAILED
	case codes.InvalidArgument:
		return environmentpb.RuntimeConnectionState_RUNTIME_CONNECTION_STATE_INVALID_IDENTITY
	case codes.Aborted:
		return environmentpb.RuntimeConnectionState_RUNTIME_CONNECTION_STATE_BOOT_CHANGED
	default:
		return environmentpb.RuntimeConnectionState_RUNTIME_CONNECTION_STATE_DIAL_FAILED
	}
}

func (o *AssignmentObserver) nextConnectionGeneration() uint64 {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.connectionGen++
	return o.connectionGen
}

func (o *AssignmentObserver) setObservation(uid string, token uint64, observation *environmentpb.RuntimeObservation) {
	o.mu.Lock()
	defer o.mu.Unlock()
	worker, current := o.workers[uid]
	if current && worker.token == token {
		observation.AssignmentGeneration = o.assignments[uid].Generation
		o.observations[uid] = observation
	}
}

func sameRuntime(a, b *environmentpb.RuntimeAssignment) bool {
	return assignmentCanBeObserved(b) && a.EnvironmentUid == b.EnvironmentUid && a.EnvironmentName == b.EnvironmentName && a.IncarnationUid == b.IncarnationUid && a.ExpectedPeerUri == b.ExpectedPeerUri && a.Host == b.Host && a.Port == b.Port && a.AcceptedBootId == b.AcceptedBootId
}

// Revalidate the current row before taking a reference to the watched connection.
// The controller can withdraw an assignment before this replica receives its watch update.
func (o *AssignmentObserver) admit(a *environmentpb.RuntimeAssignment, uid, expected string, held bool) (*runtimeConnection, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	c := o.live[uid]
	if !o.synchronized || a == nil || a.EnvironmentUid != uid || !proto.Equal(a, o.assignments[uid]) || c == nil || !matchesEndpoint(a, c.destination) || a.AcceptedBootId != c.bootID ||
		(a.Admission != environmentpb.RuntimeAdmission_RUNTIME_ADMISSION_SERVING && !(held && a.Admission == environmentpb.RuntimeAdmission_RUNTIME_ADMISSION_DRAINING)) {
		return nil, environmentUnavailable(executorpb.ExecutionEnvironmentFailure_STATE_CONTROL_ROUTE_UNAVAILABLE)
	}
	if expected != "" && expected != c.podUID {
		return nil, status.Error(codes.Aborted, "Runtime incarnation changed")
	}
	return c, nil
}

type AssignmentLookup func(context.Context, string) (*environmentpb.RuntimeAssignment, error)

func (g *Server) gatewayConnection(ctx context.Context, uid, expected string, held bool) (*runtimeConnection, error) {
	ctx, cancel := context.WithTimeout(ctx, g.config.ControlTiming.LivenessTimeout)
	defer cancel()
	a, err := g.lookup(ctx, uid)
	if err != nil {
		return nil, environmentUnavailable(executorpb.ExecutionEnvironmentFailure_STATE_CONTROL_ROUTE_UNAVAILABLE)
	}
	return g.observer.admit(a, uid, expected, held)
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
