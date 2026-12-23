package sandboxcontroller

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/recordstore"
	recordstoretesting "github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/recordstore/testing"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/runtimecredentials"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/sandboxapi"
	"github.com/agentydragon/ducktape/agentplane/policy/identitycache"
	policypb "github.com/agentydragon/ducktape/agentplane/policy/v1"
	"github.com/agentydragon/ducktape/agentplane/testing/grpcserver"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/emptypb"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/event"
)

// watchServer serves each WatchIdentities call from the next session the test opens; closing a session breaks
// its stream.
type watchServer struct {
	policypb.UnimplementedPolicyServiceServer
	sessions chan chan *policypb.WatchIdentitiesResponse
}

func (s *watchServer) WatchIdentities(_ *policypb.WatchIdentitiesRequest, stream grpc.ServerStreamingServer[policypb.WatchIdentitiesResponse]) error {
	select {
	case session := <-s.sessions:
		for frame := range session {
			if err := stream.Send(frame); err != nil {
				return err
			}
		}
		return status.Error(codes.Unavailable, "test stream ended")
	case <-stream.Context().Done():
		return stream.Context().Err()
	}
}

// controllableView is the real identitycache view fed by a PolicyService watch stream the test drives, so the
// reconciler sees the version, stale and recovery behavior it has in production. Its setters return once the
// view reflects the change.
type controllableView struct {
	*identitycache.Cache
	server *watchServer
	// session is the open stream, nil while the view is stale.
	session    chan *policypb.WatchIdentitiesResponse
	identities map[string]string
}

// newControllableView is a current, empty view that turns stale as soon as its stream breaks.
func newControllableView(t *testing.T) *controllableView {
	t.Helper()
	return newControllableViewWithGrace(t, 0)
}

// newControllableViewWithGrace keeps answering for grace after its stream breaks.
func newControllableViewWithGrace(t *testing.T, grace time.Duration) *controllableView {
	t.Helper()
	server := &watchServer{sessions: make(chan chan *policypb.WatchIdentitiesResponse)}
	grpcServer := grpc.NewServer()
	policypb.RegisterPolicyServiceServer(grpcServer, server)
	cache, err := identitycache.New(policypb.NewPolicyServiceClient(grpcserver.ConnectInMemory(t, grpcServer)), grace)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); _ = cache.Run(ctx) }()
	t.Cleanup(func() { cancel(); <-done })
	v := &controllableView{Cache: cache, server: server, identities: map[string]string{}}
	v.setStale(false)
	return v
}

func policyIdentity(name, uid string) *policypb.Identity {
	return &policypb.Identity{Identity: &policypb.PolicyResourceIdentity{Namespace: "test-policies", Name: name, Uid: uid}}
}

// waitUntil returns once the view's Snapshot satisfies condition.
func (v *controllableView) waitUntil(condition func(identitycache.Snapshot) bool) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	snapshot := v.Snapshot()
	for !condition(snapshot) {
		var err error
		if snapshot, err = v.WaitAfter(ctx, snapshot.Version); err != nil {
			panic("the view did not reach the expected state: " + err.Error())
		}
	}
}

// setIdentity makes the view hold a live Identity; while the view is stale it takes effect once the view recovers.
func (v *controllableView) setIdentity(name, uid string) {
	v.identities[name] = uid
	if v.session == nil {
		return
	}
	v.session <- &policypb.WatchIdentitiesResponse{Frame: &policypb.WatchIdentitiesResponse_Upsert{Upsert: policyIdentity(name, uid)}}
	v.waitUntil(func(s identitycache.Snapshot) bool {
		got, ok, err := s.Lookup(name)
		return err == nil && ok && got.UID == uid
	})
}

// removeIdentity makes the view drop the Identity.
func (v *controllableView) removeIdentity(name string) {
	uid := v.identities[name]
	delete(v.identities, name)
	if v.session == nil {
		return
	}
	v.session <- &policypb.WatchIdentitiesResponse{Frame: &policypb.WatchIdentitiesResponse_Removed{
		Removed: &policypb.PolicyResourceIdentity{Namespace: "test-policies", Name: name, Uid: uid},
	}}
	v.waitUntil(func(s identitycache.Snapshot) bool { _, ok, err := s.Lookup(name); return err == nil && !ok })
}

// setStale breaks the stream, which turns the view stale once its grace runs out, or reopens it with a snapshot of
// the Identities set so far, which makes the view current.
func (v *controllableView) setStale(stale bool) {
	if stale == (v.session == nil) {
		return
	}
	if stale {
		close(v.session)
		v.session = nil
		v.waitUntil(func(s identitycache.Snapshot) bool {
			_, _, err := s.Lookup("")
			return errors.Is(err, identitycache.ErrStale)
		})
		return
	}
	v.session = make(chan *policypb.WatchIdentitiesResponse)
	v.server.sessions <- v.session
	var identities []*policypb.Identity
	for name, uid := range v.identities {
		identities = append(identities, policyIdentity(name, uid))
	}
	v.session <- &policypb.WatchIdentitiesResponse{Frame: &policypb.WatchIdentitiesResponse_Snapshot{Snapshot: &policypb.IdentityChunk{Identities: identities}}}
	v.session <- &policypb.WatchIdentitiesResponse{Frame: &policypb.WatchIdentitiesResponse_SnapshotComplete{SnapshotComplete: &emptypb.Empty{}}}
	v.waitUntil(func(s identitycache.Snapshot) bool { _, _, err := s.Lookup(""); return err == nil })
}

// testSandboxes reads the named Sandboxes from their rows.
func testSandboxes(t *testing.T, names ...string) client.Reader {
	t.Helper()
	rows, _ := recordstoretesting.Listening(t)
	for _, name := range names {
		if err := rows.Create(t.Context(), &sandboxapi.Sandbox{ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: name}}); err != nil {
			t.Fatal(err)
		}
	}
	return recordstore.Reader{Store: rows}
}

// listCounter counts List calls, so a test can tell the source has begun a round.
type listCounter struct {
	client.Reader
	mu    sync.Mutex
	lists int
}

func (c *listCounter) List(ctx context.Context, list client.ObjectList, opts ...client.ListOption) error {
	c.mu.Lock()
	c.lists++
	c.mu.Unlock()
	return c.Reader.List(ctx, list, opts...)
}

func (c *listCounter) count() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.lists
}

// failingLists fails as many Lists as failures holds, counting it down.
type failingLists struct {
	client.Reader
	mu       *sync.Mutex
	failures *int
}

func (r *failingLists) List(ctx context.Context, list client.ObjectList, opts ...client.ListOption) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if *r.failures > 0 {
		*r.failures--
		return errors.New("list unavailable")
	}
	return r.Reader.List(ctx, list, opts...)
}

// startIdentityChangeSource runs the source until the test ends and returns the Sandboxes it enqueues, after the
// round the source runs on start.
func startIdentityChangeSource(t *testing.T, view *controllableView, objects client.Reader) <-chan event.GenericEvent {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	changes := make(chan event.GenericEvent)
	done := make(chan error)
	go func() {
		done <- identityChangeSource{view: view.Cache, objects: objects, namespace: namespace, changes: changes}.Start(ctx)
	}()
	t.Cleanup(func() {
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
	})
	var sandboxes sandboxapi.SandboxList
	if err := objects.List(ctx, &sandboxes, client.InNamespace(namespace)); err != nil {
		t.Fatal(err)
	}
	for range sandboxes.Items {
		receive(t, changes)
	}
	return changes
}

func receive(t *testing.T, changes <-chan event.GenericEvent) string {
	t.Helper()
	select {
	case e := <-changes:
		return e.Object.GetName()
	case <-time.After(10 * time.Second):
		t.Fatal("no Sandbox enqueued")
		return ""
	}
}

func TestIdentityChangeEnqueuesEverySandbox(t *testing.T) {
	t.Parallel()
	view := newControllableView(t)
	changes := startIdentityChangeSource(t, view, testSandboxes(t, "a", "b"))
	view.setIdentity("any", "uid")
	got := map[string]bool{receive(t, changes): true, receive(t, changes): true}
	if !got["a"] || !got["b"] {
		t.Errorf("enqueued %v, want a and b", got)
	}
}

// A change landing while the previous change is still being enqueued must start another round.
func TestIdentityChangeDuringEnqueueIsNotLost(t *testing.T) {
	t.Parallel()
	view := newControllableView(t)
	objects := &listCounter{Reader: testSandboxes(t, "only")}
	changes := startIdentityChangeSource(t, view, objects)
	before := objects.count()
	view.setIdentity("first", "uid-1")
	for objects.count() == before {
		time.Sleep(time.Millisecond) // Until the source has begun the first round and is blocked sending it.
	}
	// This change lands during the first round's enqueue and must not be lost.
	view.setIdentity("late", "uid-2")
	for round := 1; round <= 2; round++ {
		if got := receive(t, changes); got != "only" {
			t.Fatalf("round %d enqueued %q, want only", round, got)
		}
	}
}

func TestIdentityChangeRetriesAFailedList(t *testing.T) {
	t.Parallel()
	view := newControllableView(t)
	var mu sync.Mutex
	failures := 0
	objects := &failingLists{Reader: testSandboxes(t, "only"), mu: &mu, failures: &failures}
	changes := startIdentityChangeSource(t, view, objects)
	mu.Lock()
	failures = 1
	mu.Unlock()
	view.setIdentity("any", "uid")
	if got := receive(t, changes); got != "only" {
		t.Errorf("enqueued %q after the failed list, want only", got)
	}
}

// A Sandbox whose start is held as IdentityUnknown is requeued when the real view goes stale and again when it
// resyncs, so the held start retries once the view answers; a Reconcile in between reads Unknown, then the live Identity.
func TestAHeldStartIsRequeuedWhenTheViewGoesStaleAndRecovers(t *testing.T) {
	t.Parallel()
	view := newControllableViewWithGrace(t, 50*time.Millisecond)
	view.setIdentity(defaultTestIdentity, "00000000-0000-4000-8000-00000000000a")
	changes := startIdentityChangeSource(t, view, testSandboxes(t, "held"))

	// The stream breaks; the view keeps answering through the grace, then turns stale on expiry.
	view.setStale(true)
	if got := receive(t, changes); got != "held" {
		t.Fatalf("enqueued %q on the view turning stale, want held", got)
	}
	r := &Reconciler{Identities: view.Cache}
	lookup, err := r.readIdentity(&sandboxapi.Sandbox{Spec: sandboxapi.SandboxSpec{Identity: &sandboxapi.IdentityRef{Name: defaultTestIdentity, UID: "00000000-0000-4000-8000-00000000000a"}}})
	if err != nil {
		t.Fatal(err)
	}
	if _, unknown := lookup.(runtimecredentials.UnknownIdentity); !unknown {
		t.Fatalf("stale view read as %T, want UnknownIdentity", lookup)
	}

	view.setStale(false)
	if got := receive(t, changes); got != "held" {
		t.Fatalf("enqueued %q on the view resyncing, want held", got)
	}
	lookup, err = r.readIdentity(&sandboxapi.Sandbox{Spec: sandboxapi.SandboxSpec{Identity: &sandboxapi.IdentityRef{Name: defaultTestIdentity, UID: "00000000-0000-4000-8000-00000000000a"}}})
	if err != nil {
		t.Fatal(err)
	}
	if _, live := lookup.(runtimecredentials.LiveIdentity); !live {
		t.Fatalf("resynced view read as %T, want LiveIdentity", lookup)
	}
}
