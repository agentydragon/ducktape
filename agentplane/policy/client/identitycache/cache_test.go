package identitycache

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	"github.com/agentydragon/ducktape/agentplane/policy/api/policypb"
	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"
	"github.com/agentydragon/ducktape/agentplane/testing/grpcserver"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/emptypb"
)

// fakePolicy serves each WatchIdentities call from the next scripted session; closing a session ends its stream.
type fakePolicy struct {
	policypb.UnimplementedPolicyServiceServer
	sessions chan chan *policypb.WatchIdentitiesResponse

	mu sync.Mutex
	// stored is what GetIdentity reads, standing in for the API server ahead of the watch.
	stored map[string]*policypb.Identity
	gets   int
}

func (f *fakePolicy) GetIdentity(_ context.Context, request *policypb.GetIdentityRequest) (*policypb.GetIdentityResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.gets++
	identity, ok := f.stored[request.GetName()]
	if !ok {
		return nil, status.Error(codes.NotFound, "fake Identity not found")
	}
	return &policypb.GetIdentityResponse{Identity: identity}, nil
}

func (f *fakePolicy) ResolveIdentityReference(_ context.Context, request *policypb.ResolveIdentityReferenceRequest) (*policypb.ResolveIdentityReferenceResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for name, record := range f.stored {
		uid := record.GetIdentity().GetUid()
		if name == request.GetName() || uid == request.GetUid() {
			return &policypb.ResolveIdentityReferenceResponse{Identity: &identitypb.Identity{Name: name, Uid: uid}}, nil
		}
	}
	return nil, status.Error(codes.NotFound, "fake Identity not found")
}

func (f *fakePolicy) store(identities ...*policypb.Identity) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, identity := range identities {
		f.stored[identity.GetIdentity().GetName()] = identity
	}
}

func (f *fakePolicy) getCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.gets
}

func (f *fakePolicy) WatchIdentities(_ *policypb.WatchIdentitiesRequest, stream grpc.ServerStreamingServer[policypb.WatchIdentitiesResponse]) error {
	select {
	case session := <-f.sessions:
		for frame := range session {
			if err := stream.Send(frame); err != nil {
				return err
			}
		}
		return status.Error(codes.Unavailable, "fake stream ended")
	case <-stream.Context().Done():
		return stream.Context().Err()
	}
}

type clock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *clock) read() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *clock) advance(by time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(by)
}

func start(t *testing.T, grace time.Duration) (*Cache, *fakePolicy, *clock) {
	t.Helper()
	fakeClock := &clock{now: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)}
	cache, fake := startOn(t, grace, fakeClock.read)
	return cache, fake, fakeClock
}

// startOn starts a view on the given clock; tests that need the grace timer to fire use time.Now.
func startOn(t *testing.T, grace time.Duration, now func() time.Time, opts ...Option) (*Cache, *fakePolicy) {
	t.Helper()
	fake := &fakePolicy{sessions: make(chan chan *policypb.WatchIdentitiesResponse), stored: map[string]*policypb.Identity{}}
	server := grpc.NewServer()
	policypb.RegisterPolicyServiceServer(server, fake)
	conn := grpcserver.ConnectInMemory(t, server)
	cache, err := New(policypb.NewPolicyServiceClient(conn), grace, opts...)
	if err != nil {
		t.Fatal(err)
	}
	cache.now = now
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); _ = cache.Run(ctx) }()
	t.Cleanup(func() { cancel(); <-done })
	return cache, fake
}

func identity(name, uid string) *policypb.Identity {
	return &policypb.Identity{Identity: &policypb.PolicyResourceIdentity{Namespace: "fake-policies", Name: name, Uid: uid}}
}

// opening is a watch's opening: an upsert per Identity, then caught_up.
func opening(identities ...*policypb.Identity) []*policypb.WatchIdentitiesResponse {
	frames := make([]*policypb.WatchIdentitiesResponse, 0, len(identities)+1)
	for _, identity := range identities {
		frames = append(frames, upsert(identity))
	}
	return append(frames, caughtUp())
}

func caughtUp() *policypb.WatchIdentitiesResponse {
	return &policypb.WatchIdentitiesResponse{Frame: &policypb.WatchIdentitiesResponse_CaughtUp{CaughtUp: &emptypb.Empty{}}}
}

func upsert(identity *policypb.Identity) *policypb.WatchIdentitiesResponse {
	return &policypb.WatchIdentitiesResponse{Frame: &policypb.WatchIdentitiesResponse_Upsert{Upsert: identity}}
}

func removed(name, uid string) *policypb.WatchIdentitiesResponse {
	return &policypb.WatchIdentitiesResponse{Frame: &policypb.WatchIdentitiesResponse_Removed{
		Removed: &policypb.PolicyResourceIdentity{Namespace: "fake-policies", Name: name, Uid: uid},
	}}
}

func open(fake *fakePolicy) chan *policypb.WatchIdentitiesResponse {
	session := make(chan *policypb.WatchIdentitiesResponse)
	fake.sessions <- session
	return session
}

func send(session chan *policypb.WatchIdentitiesResponse, frames ...*policypb.WatchIdentitiesResponse) {
	for _, frame := range frames {
		session <- frame
	}
}

// waitForSnapshot checks the current view, then waits for later publications.
func waitForSnapshot(t *testing.T, cache *Cache, what string, condition func(Snapshot) bool) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	for snapshot := cache.Snapshot(); !condition(snapshot); {
		next, err := cache.WaitAfter(ctx, snapshot.Version)
		if err != nil {
			t.Fatalf("waiting for %s: %v", what, err)
		}
		snapshot = next
	}
}

func TestCacheIsStaleUntilTheFirstCaughtUps(t *testing.T) {
	cache, fake, _ := start(t, time.Minute)
	session := open(fake)
	if _, _, err := cache.Lookup("fake-agent"); !errors.Is(err, ErrStale) {
		t.Fatalf("before any frame: %v, want ErrStale", err)
	}
	send(session, upsert(identity("fake-agent", "uid-1")))
	if _, _, err := cache.Lookup("fake-agent"); !errors.Is(err, ErrStale) {
		t.Fatalf("before the opening completes: %v, want ErrStale", err)
	}
	send(session, caughtUp())
	waitForSnapshot(t, cache, "the opening", func(view Snapshot) bool { _, ok, _ := view.Lookup("fake-agent"); return ok })
	if got, _, _ := cache.Lookup("fake-agent"); got != (auth.Identity{Name: "fake-agent", UID: "uid-1"}) {
		t.Fatalf("lookup = %v", got)
	}
}

func TestWaitCurrentReturnsOnceTheFirstCaughtUps(t *testing.T) {
	cache, fake, _ := start(t, time.Minute)
	session := open(fake)
	waited := make(chan error, 1)
	go func() { waited <- cache.WaitCurrent(t.Context()) }()
	send(session, upsert(identity("fake-agent", "uid-1")))
	select {
	case err := <-waited:
		t.Fatalf("returned before the opening completed: %v", err)
	default:
	}
	send(session, caughtUp())
	if err := <-waited; err != nil {
		t.Fatal(err)
	}
}

func TestWaitCurrentEndsWithItsContext(t *testing.T) {
	cache, fake, _ := start(t, time.Minute)
	open(fake)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := cache.WaitCurrent(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("got %v, want context.Canceled", err)
	}
}

func TestCacheTreatsUIDlessIdentitiesAsGone(t *testing.T) {
	cache, fake, _ := start(t, time.Minute)
	session := open(fake)
	send(session, opening(identity("live-agent", "uid-live"), identity("uidless-agent", ""))...)
	waitForSnapshot(t, cache, "the opening", func(view Snapshot) bool { _, err := view.List(); return err == nil })
	listed, _ := cache.List()
	if len(listed) != 1 || listed[0].Name != "live-agent" {
		t.Fatalf("listed = %v", listed)
	}
}

func TestWaitForUIDFollowsReplacementAndHonorsCancellation(t *testing.T) {
	cache, fake, _ := start(t, time.Minute)
	session := open(fake)
	send(session, opening(identity("fake-agent", "uid-old"))...)
	if err := cache.WaitCurrent(t.Context()); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	send(session, upsert(identity("fake-agent", "uid-new")))
	got, err := cache.WaitForUID(ctx, "uid-new")
	if err != nil || got.Name != "fake-agent" || got.UID != "uid-new" {
		t.Fatalf("replacement: %+v, %v", got, err)
	}
	cancel()
	if _, err := cache.WaitForUID(ctx, "uid-old"); !errors.Is(err, context.Canceled) {
		t.Fatalf("waiting for old UID: %v", err)
	}
}

func TestCacheFollowsUpsertsAndRemovesOnlyTheNamedIncarnation(t *testing.T) {
	cache, fake, _ := start(t, time.Minute)
	session := open(fake)
	send(session, opening(identity("fake-agent", "uid-old"))...)
	waitForSnapshot(t, cache, "the opening", func(view Snapshot) bool { _, ok, _ := view.Lookup("fake-agent"); return ok })
	before := cache.Snapshot()
	// A same-name replacement can arrive before the old incarnation's removal.
	send(session, upsert(identity("fake-agent", "uid-new")), removed("fake-agent", "uid-old"), upsert(identity("other-agent", "uid-other")))
	waitForSnapshot(t, cache, "the upserts", func(view Snapshot) bool { _, ok, _ := view.Lookup("other-agent"); return ok })
	if got, ok, _ := cache.Lookup("fake-agent"); !ok || got.UID != "uid-new" {
		t.Fatalf("after replacement: %v %v, want uid-new", got, ok)
	}
	if _, found, err := cache.LookupUID("uid-old"); err != nil || found {
		t.Fatalf("old UID still selectable: found=%v, err=%v", found, err)
	}
	if got, ok, err := before.LookupUID("uid-old"); err != nil || !ok || got.Name != "fake-agent" {
		t.Fatalf("old opening changed: %v, %v", got, err)
	}
	if got, ok, err := cache.LookupUID("uid-new"); err != nil || !ok || got.Name != "fake-agent" {
		t.Fatalf("missing successor: %v, %v", got, err)
	}
	send(session, removed("fake-agent", "uid-new"))
	waitForSnapshot(t, cache, "the removal", func(view Snapshot) bool { _, ok, err := view.Lookup("fake-agent"); return err == nil && !ok })
}

func TestCacheOpensFromUpsertsAndKeepsChangesThroughACheckpoint(t *testing.T) {
	cache, fake, _ := start(t, time.Minute)
	session := open(fake)
	send(session, upsert(identity("fake-agent", "uid-1")), caughtUp())
	waitForSnapshot(t, cache, "the opening upserts", func(view Snapshot) bool { _, ok, _ := view.Lookup("fake-agent"); return ok })
	send(session, upsert(identity("other-agent", "uid-other")), caughtUp(), upsert(identity("last-agent", "uid-last")))
	waitForSnapshot(t, cache, "the upsert after the checkpoint", func(view Snapshot) bool { _, ok, _ := view.Lookup("last-agent"); return ok })
	if _, ok, _ := cache.Lookup("other-agent"); !ok {
		t.Fatal("a checkpoint dropped a change made after the first caught_up")
	}
}

func TestCacheAnswersWithinGraceAfterABreakThenRefusesUntilResynced(t *testing.T) {
	cache, fake, fakeClock := start(t, 10*time.Second)
	first := open(fake)
	send(first, opening(identity("fake-agent", "uid-1"), identity("deleted-while-away", "uid-2"))...)
	waitForSnapshot(t, cache, "the opening", func(view Snapshot) bool { _, ok, _ := view.Lookup("fake-agent"); return ok })
	close(first)
	second := open(fake) // The cache has reconnected.
	if _, ok, err := cache.Lookup("fake-agent"); err != nil || !ok {
		t.Fatalf("within grace: %v %v, want the last view", ok, err)
	}
	fakeClock.advance(10 * time.Second)
	if _, _, err := cache.Lookup("fake-agent"); !errors.Is(err, ErrStale) {
		t.Fatalf("after grace: %v, want ErrStale", err)
	}
	send(second, opening(identity("fake-agent", "uid-1"))...)
	waitForSnapshot(t, cache, "the resync", func(view Snapshot) bool { _, err := view.List(); return err == nil })
	if _, ok, _ := cache.Lookup("deleted-while-away"); ok {
		t.Fatal("an Identity deleted while disconnected survived the resync")
	}
}

// A stale view recovers by resyncing; the controller that gated starts on it re-runs only because this bumps the version.
func TestWaitAfterWakesWhenAStaleViewResyncs(t *testing.T) {
	cache, fake, _ := start(t, 0)
	first := open(fake)
	send(first, opening(identity("fake-agent", "uid-1"))...)
	if err := cache.WaitCurrent(t.Context()); err != nil {
		t.Fatal(err)
	}
	close(first)
	waitForSnapshot(t, cache, "the break", func(view Snapshot) bool { _, err := view.List(); return errors.Is(err, ErrStale) })
	stale := cache.Snapshot()
	second := open(fake)
	send(second, opening(identity("fake-agent", "uid-1"))...)
	resynced, err := cache.WaitAfter(t.Context(), stale.Version)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok, err := resynced.Lookup("fake-agent"); err != nil || !ok {
		t.Fatalf("after the resync: %v %v, want a current view", ok, err)
	}
}

func TestGetIdentityUIDReadsThroughOnlyWhenTheCurrentViewMisses(t *testing.T) {
	cache, fake, fakeClock := start(t, 10*time.Second)
	session := open(fake)
	if _, _, err := cache.GetIdentityUID(context.Background(), "fake-agent"); !errors.Is(err, ErrStale) || fake.getCount() != 0 {
		t.Fatalf("before the opening: %v after %d reads, want ErrStale without reading", err, fake.getCount())
	}
	send(session, opening(identity("cached-agent", "uid-cached"))...)
	waitForSnapshot(t, cache, "the opening", func(view Snapshot) bool { _, ok, _ := view.Lookup("cached-agent"); return ok })
	if uid, ok, err := cache.GetIdentityUID(context.Background(), "cached-agent"); err != nil || !ok || uid != "uid-cached" || fake.getCount() != 0 {
		t.Fatalf("hit: %q %v %v after %d reads, want uid-cached without reading", uid, ok, err, fake.getCount())
	}
	fake.store(identity("just-created-agent", "uid-just-created"))
	if uid, ok, err := cache.GetIdentityUID(context.Background(), "just-created-agent"); err != nil || !ok || uid != "uid-just-created" {
		t.Fatalf("created ahead of the watch: %q %v %v, want uid-just-created", uid, ok, err)
	}
	if _, ok, err := cache.GetIdentityUID(context.Background(), "absent-agent"); err != nil || ok {
		t.Fatalf("absent-agent: %v %v, want not found", ok, err)
	}
	close(session)
	open(fake)
	fakeClock.advance(10 * time.Second)
	reads := fake.getCount()
	if _, _, err := cache.GetIdentityUID(context.Background(), "just-created-agent"); !errors.Is(err, ErrStale) || fake.getCount() != reads {
		t.Fatalf("after grace: %v, want ErrStale without reading", err)
	}
}

func TestReferenceLookupReadsMissesWithoutGettingFullRecords(t *testing.T) {
	cache, fake := startOn(t, StandardGrace, time.Now, WithReferenceLookup())
	session := open(fake)
	send(session, opening()...)
	waitForSnapshot(t, cache, "the opening", func(view Snapshot) bool { return view.current })
	fake.store(identity("fresh-agent", "uid-fresh"))
	if uid, ok, err := cache.GetIdentityUID(t.Context(), "fresh-agent"); err != nil || !ok || uid != "uid-fresh" {
		t.Fatalf("lookup by name: %q %t %v", uid, ok, err)
	}
	if name, ok, err := cache.GetIdentityName(t.Context(), "uid-fresh"); err != nil || !ok || name != "fresh-agent" {
		t.Fatalf("lookup by UID: %q %t %v", name, ok, err)
	}
	if gets := fake.getCount(); gets != 0 {
		t.Fatalf("read %d full records, want none", gets)
	}
}
