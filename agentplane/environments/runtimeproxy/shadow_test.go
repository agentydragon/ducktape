package runtimeproxy

import (
	"context"
	"io"
	"net"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	environmentruntimepb "github.com/agentydragon/ducktape/agentplane/env/runtime/control/environmentruntimepb"
	environmentpb "github.com/agentydragon/ducktape/agentplane/environments/v1"
	"github.com/agentydragon/ducktape/agentplane/harness_host"
	harnesshostpb "github.com/agentydragon/ducktape/agentplane/harness_host/harnesshostpb"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	sandboxapi "github.com/agentydragon/ducktape/agentplane/sandboxes/api"
	"github.com/agentydragon/ducktape/agentplane/testing/grpcserver"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/emptypb"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func assignmentChunk(uid string, generation uint64) *environmentpb.WatchRuntimeAssignmentsResponse {
	return &environmentpb.WatchRuntimeAssignmentsResponse{Frame: &environmentpb.WatchRuntimeAssignmentsResponse_Snapshot{
		Snapshot: &environmentpb.RuntimeAssignmentsSnapshot{Assignments: []*environmentpb.RuntimeAssignment{{EnvironmentUid: uid, Generation: generation}}},
	}}
}

func assignmentComplete() *environmentpb.WatchRuntimeAssignmentsResponse {
	return &environmentpb.WatchRuntimeAssignmentsResponse{Frame: &environmentpb.WatchRuntimeAssignmentsResponse_SnapshotComplete{SnapshotComplete: &emptypb.Empty{}}}
}

// Sample before the next receive, while the completed snapshot is still synchronized.
func replayAssignments(inventory *ShadowInventory, sample func(), frames ...*environmentpb.WatchRuntimeAssignmentsResponse) error {
	return inventory.Follow(func() (*environmentpb.WatchRuntimeAssignmentsResponse, error) {
		if len(frames) == 0 {
			sample()
			return nil, io.EOF
		}
		frame := frames[0]
		frames = frames[1:]
		return frame, nil
	})
}

func TestShadowStagesReplacementUntilComplete(t *testing.T) {
	var inventory ShadowInventory
	proxy := &Server{connections: newConnections()}
	check := func(synced bool, generation uint64) {
		t.Helper()
		got := proxy.ShadowReport(&inventory)
		if got.Synchronized != synced || len(got.Observations) != 1 || got.Observations[0].EnvironmentUid != "env" || got.Observations[0].AssignmentGeneration != generation {
			t.Fatalf("want sync=%v generation=%d, got %v", synced, generation, got)
		}
	}
	if err := replayAssignments(&inventory, func() { check(true, 1) }, assignmentChunk("env", 1), assignmentComplete(), assignmentChunk("partial", 2)); err != io.EOF {
		t.Fatal(err)
	}
	check(false, 1)
	for _, bad := range []*environmentpb.WatchRuntimeAssignmentsResponse{
		assignmentChunk("env", 3), assignmentChunk("", 3), assignmentChunk("other", 0), {},
	} {
		err := replayAssignments(&inventory, func() { t.Fatal("accepted malformed snapshot") }, assignmentChunk("env", 2), bad, assignmentComplete())
		if status.Code(err) != codes.InvalidArgument {
			t.Fatalf("bad frame %v: %v", bad, err)
		}
		check(false, 1)
	}
	if err := replayAssignments(&inventory, func() { check(true, 4) }, assignmentChunk("env", 4), assignmentComplete()); err != io.EOF {
		t.Fatal(err)
	}
	check(false, 4)
}

type shadowHost struct {
	harnesshostpb.UnimplementedHarnessHostServer
	pulses  chan struct{}
	watches atomic.Int32
}

func (h *shadowHost) WatchSessions(_ *harnesshostpb.WatchSessionsRequest, stream harnesshostpb.HarnessHost_WatchSessionsServer) error {
	h.watches.Add(1)
	if err := stream.SendHeader(metadata.Pairs(harnesshost.SessionVersionMetadataKey, harnesshost.SessionVersion)); err != nil {
		return err
	}
	for {
		select {
		case <-stream.Context().Done():
			return stream.Context().Err()
		case <-h.pulses:
			if err := stream.Send(&harnesshostpb.WatchSessionsResponse{Update: &harnesshostpb.WatchSessionsResponse_CaughtUp{CaughtUp: &harnesshostpb.CaughtUp{}}}); err != nil {
				return err
			}
		}
	}
}

type shadowRuntime struct {
	environmentruntimepb.UnimplementedEnvironmentRuntimeServer
	streams chan (<-chan string)
	watches atomic.Int32
}

func (r *shadowRuntime) WatchState(req *environmentruntimepb.WatchStateRequest, stream grpc.ServerStreamingServer[environmentruntimepb.WatchStateResponse]) error {
	r.watches.Add(1)
	// A cancelled handler can still be receiving when its replacement starts.
	// Bind each watch to its own feed so it cannot steal the next boot.
	var boots <-chan string
	select {
	case <-stream.Context().Done():
		return stream.Context().Err()
	case boots = <-r.streams:
	}
	for {
		select {
		case <-stream.Context().Done():
			return stream.Context().Err()
		case boot := <-boots:
			if err := stream.Send(&environmentruntimepb.WatchStateResponse{
				SandboxUid: req.SandboxUid, IncarnationUid: req.IncarnationUid, EnvironmentRuntimeBootId: boot,
			}); err != nil {
				return err
			}
		}
	}
}

func TestShadowOutageDoesNotInterruptSessionsOrMaskRuntimeFailure(t *testing.T) {
	f := newSandboxFixture(t)
	server := f.newServer(t)
	d, err := server.runtimeDestination(t.Context(), f.sandbox)
	if err != nil {
		t.Fatal(err)
	}
	credentials, err := f.runtimeTLS.ServerCredentials(peertls.RuntimeProxyURI)
	if err != nil {
		t.Fatal(err)
	}
	backend := grpc.NewServer(grpc.Creds(credentials))
	runtime := &shadowRuntime{streams: make(chan (<-chan string), 1)}
	host := &shadowHost{pulses: make(chan struct{}, 1)}
	environmentruntimepb.RegisterEnvironmentRuntimeServer(backend, runtime)
	harnesshostpb.RegisterHarnessHostServer(backend, host)
	d.target = grpcserver.Serve(t, backend)
	uid := string(f.sandbox.UID)
	var inventory ShadowInventory
	firstBoots, secondBoots := make(chan string, 1), make(chan string, 1)
	start := func(boots chan string, boot string) (*runtimeConnection, <-chan struct{}, <-chan error) {
		t.Helper()
		boots <- boot
		runtime.streams <- boots
		_, done, result := runObserver(t, server, d)
		return awaitConnection(t, server, uid, boot, done), done, result
	}
	original, done, result := start(firstBoots, "first")
	proxy := serveServer(t, server, func(s *grpc.Server) { server.RegisterProxy(s); server.RegisterGateway(s) })
	ctx, cancel := context.WithTimeout(f.callerContext(peertls.SessionsURI), 15*time.Second)
	defer cancel()
	watch, err := harnesshostpb.NewHarnessHostClient(proxy).WatchSessions(ctx, &harnesshostpb.WatchSessionsRequest{})
	if err != nil {
		t.Fatal(err)
	}
	pulse := func() {
		t.Helper()
		host.pulses <- struct{}{}
		if update, err := watch.Recv(); err != nil || update.GetCaughtUp() == nil {
			t.Fatalf("session stream: %v, %v", update, err)
		}
	}
	pulse()
	observation := func(synced bool, generation uint64) *environmentpb.RuntimeObservation {
		t.Helper()
		report := server.ShadowReport(&inventory)
		if report.Synchronized != synced || len(report.Observations) != 1 {
			t.Fatalf("report: %v", report)
		}
		o := report.Observations[0]
		if o.AssignmentGeneration != generation || o.EnvironmentUid != uid || o.Endpoint != d.target || o.PeerUri != d.peerURI || o.IncarnationUid != d.podUID {
			t.Fatalf("assignment or destination mismatch: %v", o)
		}
		return o
	}
	connected := func(synced bool, generation uint64, boot string) uint64 {
		t.Helper()
		// The connection becomes callable just before its first contact is recorded.
		ticker := time.NewTicker(time.Millisecond)
		defer ticker.Stop()
		for {
			o := observation(synced, generation)
			if o.State == environmentpb.RuntimeConnectionState_RUNTIME_CONNECTION_STATE_CONNECTED {
				if o.BootId != boot || !o.LastContact.IsValid() || o.ConnectionGeneration == 0 {
					t.Fatalf("bad contact: %v", o)
				}
				return o.ConnectionGeneration
			}
			select {
			case <-ctx.Done():
				t.Fatalf("no contact: %v", o)
			case <-ticker.C:
			}
		}
	}
	var first uint64
	err = replayAssignments(&inventory, func() {
		first = connected(true, 1, "first")
		pulse()
	}, assignmentChunk(uid, 1), assignmentComplete(), assignmentChunk(uid, 2))
	if err != io.EOF {
		t.Fatal(err)
	}
	if got := connected(false, 1, "first"); got != first {
		t.Fatalf("attempt changed on outage: %d -> %d", first, got)
	}
	pulse()
	err = replayAssignments(&inventory, func() {
		if got := server.ShadowReport(&inventory); !got.Synchronized || len(got.Observations) != 0 {
			t.Fatalf("withdrawal: %v", got)
		}
		pulse()
	}, assignmentComplete())
	if err != io.EOF {
		t.Fatal(err)
	}
	if got, err := server.connections.holder(uid); err != nil || got != original || host.watches.Load() != 1 || runtime.watches.Load() != 1 {
		t.Fatalf("shadow replaced live traffic: holder=%p, err=%v, sessions=%d, observers=%d", got, err, host.watches.Load(), runtime.watches.Load())
	}

	// Reintroduce the assignment, then change the actual boot on the existing stream.
	err = replayAssignments(&inventory, func() {
		if got := connected(true, 3, "first"); got != first {
			t.Fatalf("new attempt after resync: %d", got)
		}
	}, assignmentChunk(uid, 3), assignmentComplete())
	if err != io.EOF {
		t.Fatal(err)
	}
	failed := func(code codes.Code, generation uint64) *environmentpb.RuntimeObservation {
		t.Helper()
		waitObserver(t, done)
		if err := <-result; status.Code(err) != code {
			t.Fatalf("observer: %v, want %v", err, code)
		}
		if _, err := server.connections.holder(uid); err == nil {
			t.Fatal("failed Runtime still callable")
		}
		o := observation(false, 3)
		if o.ConnectionGeneration != generation || o.BootId != "" || o.LastContact != nil || o.State == environmentpb.RuntimeConnectionState_RUNTIME_CONNECTION_STATE_CONNECTED {
			t.Fatalf("failed attempt retained contact: %v", o)
		}
		return o
	}
	firstBoots <- "second"
	if o := failed(codes.Aborted, first); o.State != environmentpb.RuntimeConnectionState_RUNTIME_CONNECTION_STATE_BOOT_CHANGED {
		t.Fatalf("boot change: %v", o)
	}
	_, done, result = start(secondBoots, "second")
	second := connected(false, 3, "second")
	if second <= first {
		t.Fatalf("replacement reused generation %d", second)
	}
	pod := f.pod.DeepCopy()
	pod.Labels[sandboxapi.EnvironmentRuntimeCredentialMetadataKey] = "test-replacement-credential"
	if _, err := api.Clientset.CoreV1().Pods(f.namespace).Update(t.Context(), pod, metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
	secondBoots <- "second"
	failed(codes.PermissionDenied, second)
}

func TestAssignmentCanaryRequiresCompleteMatchingSnapshot(t *testing.T) {
	f := newSandboxFixture(t)
	g := f.newServer(t)
	sb := f.sandbox
	uid := string(sb.UID)
	d, err := g.runtimeDestination(t.Context(), sb)
	if err != nil {
		t.Fatal(err)
	}
	host, _, err := net.SplitHostPort(d.target)
	if err != nil {
		t.Fatal(err)
	}
	row := &sandboxapi.RuntimeAssignment{Generation: 1, Host: host, IncarnationUID: d.podUID, ExpectedPeerURI: d.peerURI, AcceptedBootID: "accepted", Admission: sandboxapi.RuntimeServing}
	view := sandboxView{identity: d.identity, assignment: row}
	c := &runtimeConnection{destination: d, bootID: "accepted"}
	check := func(discovered, serving, draining bool) {
		t.Helper()
		got, err := g.discoveryDestination(t.Context(), sb)
		if (err == nil) != discovered || discovered && !got.equal(d) {
			t.Fatalf("discovery: %v %v, want reachable=%v", got, err, discovered)
		}
		if g.assignmentAdmits(view, c, false) != serving || g.assignmentAdmits(view, c, true) != draining {
			t.Fatalf("want serving=%v drain access=%v for %v, boot %q", serving, draining, row, c.bootID)
		}
	}
	check(true, true, true)
	g.config.AssignmentCanaryUIDs = []string{uid}
	check(false, false, false)
	chunk := func() *environmentpb.WatchRuntimeAssignmentsResponse {
		frame := assignmentChunk(uid, uint64(row.Generation))
		a := frame.GetSnapshot().Assignments[0]
		a.EnvironmentName = sb.Name
		a.IncarnationUid = row.IncarnationUID
		a.Host = row.Host
		a.Port = sandboxapi.EnvironmentRuntimeServicePort
		a.ExpectedPeerUri = row.ExpectedPeerURI
		a.AcceptedBootId = row.AcceptedBootID
		a.Admission = row.Admission
		return frame
	}
	replay := func(sample func(), frames ...*environmentpb.WatchRuntimeAssignmentsResponse) {
		t.Helper()
		if err := replayAssignments(g.Inventory(), sample, frames...); err != io.EOF {
			t.Fatal(err)
		}
	}
	replay(func() { check(false, false, false) }, chunk())
	replay(func() {
		check(true, true, true)
		c.bootID = "different"
		check(true, false, false)
		c.bootID = "accepted"
		row.Generation++
		check(true, false, false)
	}, chunk(), assignmentComplete())
	if g.observerQueue.Len() != 1 {
		t.Fatal("snapshot did not enqueue the canary")
	}
	replay(func() { check(true, true, true) }, chunk(), assignmentComplete())
	check(false, false, false)
	row.Generation++
	row.Admission = sandboxapi.RuntimeDraining
	replay(func() { check(true, false, true) }, chunk(), assignmentComplete())
	row.Generation++
	row.Admission = sandboxapi.RuntimeObserveOnly
	replay(func() { check(true, false, false) }, chunk(), assignmentComplete())
	for _, change := range []func(*environmentpb.RuntimeAssignment){
		func(a *environmentpb.RuntimeAssignment) { a.Host = "192.0.2.1" },
		func(a *environmentpb.RuntimeAssignment) { a.ExpectedPeerUri = "spiffe://other" },
		func(a *environmentpb.RuntimeAssignment) { a.EnvironmentName = "replacement" },
		func(a *environmentpb.RuntimeAssignment) { a.IncarnationUid = "other" },
	} {
		frame := chunk()
		change(frame.GetSnapshot().Assignments[0])
		replay(func() { check(false, false, false) }, frame, assignmentComplete())
	}
	replay(func() { check(false, false, false) }, assignmentComplete())
	g.config.AssignmentCanaryUIDs = []string{"other"}
	check(true, true, true)
}

func TestAssignmentCanaryWatchExpiryResyncAndRollback(t *testing.T) {
	f := newSandboxFixture(t)
	g := f.newServer(t)
	sb := f.sandbox
	uid := string(sb.UID)
	d, err := g.runtimeDestination(t.Context(), sb)
	if err != nil {
		t.Fatal(err)
	}
	host, _, err := net.SplitHostPort(d.target)
	if err != nil {
		t.Fatal(err)
	}
	const boot = "accepted"
	row := &sandboxapi.RuntimeAssignment{
		Generation: 1, IncarnationUID: d.podUID, Host: host, Port: sandboxapi.EnvironmentRuntimeServicePort,
		ExpectedPeerURI: d.peerURI, AcceptedBootID: boot, Admission: sandboxapi.RuntimeServing,
	}
	view := sandboxView{identity: d.identity, assignment: row}
	c := &runtimeConnection{destination: d, identity: d.identity, podUID: d.podUID, bootID: boot, ended: make(chan struct{})}
	g.connections.accept(c)
	g.config.AssignmentCanaryUIDs = []string{uid}
	assignment := &environmentpb.RuntimeAssignment{
		EnvironmentUid: uid, EnvironmentName: sb.Name, Generation: uint64(row.Generation),
		IncarnationUid: row.IncarnationUID, Host: row.Host, Port: uint32(row.Port),
		ExpectedPeerUri: row.ExpectedPeerURI, AcceptedBootId: row.AcceptedBootID, Admission: row.Admission,
	}

	// Keep each stream open after its complete snapshot. A timeout must invalidate only discovery
	// synchronization; it must not end the authenticated connection that already serves streams.
	startWatch := func(timeout time.Duration) (quiet <-chan struct{}, done <-chan error, release func(), recvDone <-chan struct{}) {
		t.Helper()
		frames := []*environmentpb.WatchRuntimeAssignmentsResponse{
			{Frame: &environmentpb.WatchRuntimeAssignmentsResponse_Snapshot{Snapshot: &environmentpb.RuntimeAssignmentsSnapshot{Assignments: []*environmentpb.RuntimeAssignment{assignment}}}},
			assignmentComplete(),
		}
		quietCh := make(chan struct{})
		quiet = quietCh
		releaseCh := make(chan struct{})
		var releaseOnce sync.Once
		release = func() { releaseOnce.Do(func() { close(releaseCh) }) }
		recvDoneCh := make(chan struct{})
		recvDone = recvDoneCh
		var quietOnce sync.Once
		next := 0
		recv := func() (*environmentpb.WatchRuntimeAssignmentsResponse, error) {
			if next < len(frames) {
				frame := frames[next]
				next++
				return frame, nil
			}
			quietOnce.Do(func() { close(quietCh) })
			<-releaseCh
			close(recvDoneCh)
			return nil, io.EOF
		}
		doneCh := make(chan error, 1)
		done = doneCh
		go func() { doneCh <- g.Inventory().FollowWithTimeout(timeout, recv) }()
		return quiet, done, release, recvDone
	}

	quiet, done, release, recvDone := startWatch(80 * time.Millisecond)
	defer release()
	select {
	case <-quiet:
	case <-time.After(time.Second):
		t.Fatal("watch did not apply its initial complete snapshot")
	}
	if d2, err := g.discoveryDestination(t.Context(), sb); err != nil || !d2.equal(d) || !g.assignmentAdmits(view, c, false) {
		t.Fatalf("complete assignment did not admit the current destination: %v, %v", d2, err)
	}
	if got, err := g.connections.holder(uid); err != nil || got != c {
		t.Fatalf("initial connection changed: holder=%p, err=%v", got, err)
	}
	select {
	case err := <-done:
		if status.Code(err) != codes.DeadlineExceeded {
			t.Fatalf("silent watch result = %v, want deadline exceeded", err)
		}
	case <-time.After(time.Second):
		t.Fatal("silent watch did not expire")
	}
	release()
	select {
	case <-recvDone:
	case <-time.After(time.Second):
		t.Fatal("timed-out receive did not stop after stream close")
	}
	if _, err := g.discoveryDestination(t.Context(), sb); status.Code(err) != codes.Unavailable {
		t.Fatalf("unsynchronized canary discovery = %v", err)
	}
	if g.assignmentAdmits(view, c, false) {
		t.Fatal("unsynchronized canary admitted a new call")
	}
	if got, err := g.connections.holder(uid); err != nil || got != c {
		t.Fatalf("watch expiry interrupted the admitted connection: holder=%p, err=%v", got, err)
	}
	select {
	case <-c.ended:
		t.Fatal("watch expiry ended the admitted connection")
	default:
	}

	// Removing the canary UID is the explicit rollback: even with its inventory unsynchronized,
	// new calls return to workload discovery and reuse the existing connection.
	g.config.AssignmentCanaryUIDs = []string{"another-environment"}
	if legacy, err := g.discoveryDestination(t.Context(), sb); err != nil || !legacy.equal(d) || !g.assignmentAdmits(view, c, false) {
		t.Fatalf("legacy rollback did not restore discovery/admission: %v, %v", legacy, err)
	}
	if got, err := g.connections.holder(uid); err != nil || got != c {
		t.Fatalf("rollback replaced the admitted connection: holder=%p, err=%v", got, err)
	}

	// A replacement control-plane watch starts with a full snapshot before canary admission resumes.
	g.config.AssignmentCanaryUIDs = []string{uid}
	quiet, done, release, recvDone = startWatch(time.Second)
	defer release()
	select {
	case <-quiet:
	case <-time.After(time.Second):
		t.Fatal("replacement watch did not apply a complete snapshot")
	}
	if d2, err := g.discoveryDestination(t.Context(), sb); err != nil || !d2.equal(d) || !g.assignmentAdmits(view, c, false) {
		t.Fatalf("resynchronized assignment did not reopen admission: %v, %v", d2, err)
	}
	if got, err := g.connections.holder(uid); err != nil || got != c {
		t.Fatalf("resync dialed or replayed the connection: holder=%p, err=%v", got, err)
	}
	release()
	select {
	case <-recvDone:
	case <-time.After(time.Second):
		t.Fatal("replacement receive did not stop")
	}
	select {
	case err := <-done:
		if err != io.EOF {
			t.Fatalf("replacement watch result = %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("replacement watch did not stop")
	}
}

func TestPartialFramesDoNotRenewAssignmentWatch(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var inventory ShadowInventory
		start := time.Now()
		var calls int
		stop := make(chan struct{})
		defer close(stop)
		err := inventory.FollowWithTimeout(10*time.Second, func() (*environmentpb.WatchRuntimeAssignmentsResponse, error) {
			calls++
			switch calls {
			case 1:
				return assignmentComplete(), nil
			case 2:
				time.Sleep(8 * time.Second)
				return assignmentChunk("partial", 1), nil
			default:
				<-stop
				return nil, io.EOF
			}
		})
		if elapsed := time.Since(start); status.Code(err) != codes.DeadlineExceeded || elapsed != 10*time.Second || inventory.synced {
			t.Fatalf("after %v: synced=%v, error=%v", elapsed, inventory.synced, err)
		}
	})
}
