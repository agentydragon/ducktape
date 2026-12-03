package rpc

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	policypb "github.com/agentydragon/ducktape/agentplane/policy/v1"
	"github.com/agentydragon/ducktape/agentplane/policy_controller/internal/identitystore"
	"github.com/google/uuid"
)

// identitySource is what follow reads Identities from: the in-memory map of the Kubernetes informer's store, or the
// database's snapshot reads. The tests change it by name and wake follow themselves.
type identitySource interface {
	read() (map[string]*policypb.Identity, error)
	frames() watchFrames[*policypb.Identity, policypb.WatchIdentitiesResponse]
	// create adds an Identity of a new UID and returns the UID; remove deletes the Identity of name.
	create(name string) string
	remove(name string)
}

// mapSource stands in for the informer store: serveWatch reads a map by name.
type mapSource struct {
	mu    sync.Mutex
	state map[string]*policypb.Identity
}

func (s *mapSource) read() (map[string]*policypb.Identity, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make(map[string]*policypb.Identity, len(s.state))
	for name, identity := range s.state {
		out[name] = identity
	}
	return out, nil
}

func (*mapSource) frames() watchFrames[*policypb.Identity, policypb.WatchIdentitiesResponse] {
	return identityFrames(func(*policypb.Identity) *int64 { return nil }, func() *int64 { return nil }, func(*policypb.PolicyResourceIdentity) *int64 { return nil })
}

func (s *mapSource) create(name string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	uid := uuid.NewString()
	s.state[name] = &policypb.Identity{Identity: &policypb.PolicyResourceIdentity{Namespace: policyNS, Name: name, Uid: uid}}
	return uid
}

func (s *mapSource) remove(name string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.state, name)
}

// storeSource reads through the database view a WatchIdentities stream uses.
type storeSource struct {
	t     *testing.T
	store *identitystore.Store
	view  *identityView
}

func (s *storeSource) read() (map[string]*policypb.Identity, error) { return s.view.read() }

func (s *storeSource) frames() watchFrames[*policypb.Identity, policypb.WatchIdentitiesResponse] {
	return s.view.frames()
}

func (s *storeSource) create(name string) string {
	s.t.Helper()
	record, err := s.store.Create(s.t.Context(), name, "test", nil)
	if err != nil {
		s.t.Fatal(err)
	}
	return record.UID.String()
}

func (s *storeSource) remove(name string) {
	s.t.Helper()
	record, err := s.store.Get(s.t.Context(), name)
	if err == nil {
		_, err = s.store.Delete(s.t.Context(), name, record.UID, false)
	}
	if err != nil {
		s.t.Fatal(err)
	}
}

func forEachSource(t *testing.T, test func(t *testing.T, source identitySource)) {
	t.Helper()
	t.Run("kubernetes", func(t *testing.T) {
		test(t, &mapSource{state: map[string]*policypb.Identity{}})
	})
	t.Run("database", func(t *testing.T) {
		store, err := identitystore.Open(t.Context(), integrationDatabase.Clone(t), 4)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = store.Close() })
		test(t, &storeSource{t: t, store: store, view: &identityView{ctx: t.Context(), store: store, namespace: policyNS}})
	})
}

// followed runs follow over source and exposes the frames after the snapshot.
type followed struct {
	t      *testing.T
	source identitySource
	wake   chan struct{}
	frames chan *policypb.WatchIdentitiesResponse
}

type watchTestCaller struct{}

func (watchTestCaller) ResolveSubject(context.Context) (auth.Subject, error) {
	return auth.IdentityPrincipal{Identity: auth.Identity{Name: "watch-client", UID: "watch-client-uid"}}, nil
}

// followIdentities creates names in source, starts follow over it and consumes the snapshot. It returns the frames
// of the snapshot's chunks.
func followIdentities(t *testing.T, source identitySource, recheckInterval time.Duration, names ...string) (*followed, [][]*policypb.Identity) {
	t.Helper()
	for _, name := range names {
		source.create(name)
	}
	method := policypb.PolicyService_WatchIdentities_FullMethodName
	admitted, err := (auth.Methods{method: auth.AnySubject(watchTestCaller{})}).AdmitContext(t.Context(), method, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(admitted)
	f := &followed{t: t, source: source, wake: make(chan struct{}, 1), frames: make(chan *policypb.WatchIdentitiesResponse, 16)}
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = follow(ctx, f.wake, source.read, func(frame *policypb.WatchIdentitiesResponse) error {
			f.frames <- frame
			return nil
		}, source.frames(), recheckInterval)
	}()
	t.Cleanup(func() { cancel(); <-done })
	var chunks [][]*policypb.Identity
	for {
		frame := f.next()
		if frame.GetSnapshotComplete() != nil {
			return f, chunks
		}
		chunks = append(chunks, frame.GetSnapshot().GetIdentities())
	}
}

func (f *followed) next() *policypb.WatchIdentitiesResponse {
	f.t.Helper()
	select {
	case frame := <-f.frames:
		return frame
	case <-time.After(10 * time.Second):
		f.t.Fatal("no frame")
		return nil
	}
}

// changed wakes one diff pass over the source's current state.
func (f *followed) changed() { f.wake <- struct{}{} }

// expectNoMoreFrames wakes a pass over unchanged state; being later than the previous pass, it must emit nothing.
func (f *followed) expectNoMoreFrames() {
	f.t.Helper()
	f.wake <- struct{}{}
	select {
	case frame := <-f.frames:
		f.t.Fatalf("unexpected frame %v", frame)
	case <-time.After(200 * time.Millisecond):
	}
}

func TestFollowSnapshotsInChunks(t *testing.T) {
	forEachSource(t, func(t *testing.T, source identitySource) {
		names := make([]string, 0, 2*snapshotChunk+1)
		for i := range 2*snapshotChunk + 1 {
			names = append(names, fmt.Sprintf("agent-%03d", i))
		}
		_, chunks := followIdentities(t, source, DefaultWatchRecheckInterval, names...)
		if len(chunks) != 3 || len(chunks[0]) != snapshotChunk || len(chunks[1]) != snapshotChunk || len(chunks[2]) != 1 {
			t.Fatalf("chunk sizes = %v, want %d, %d, 1", chunkSizes(chunks), snapshotChunk, snapshotChunk)
		}
	})
}

func chunkSizes(chunks [][]*policypb.Identity) []int {
	var sizes []int
	for _, chunk := range chunks {
		sizes = append(sizes, len(chunk))
	}
	return sizes
}

func TestFollowEmitsOnlyUpsertWhenNameGetsNewUID(t *testing.T) {
	forEachSource(t, func(t *testing.T, source identitySource) {
		f, _ := followIdentities(t, source, DefaultWatchRecheckInterval, "fake-identity")
		source.remove("fake-identity")
		replacement := source.create("fake-identity")
		f.changed()
		if frame := f.next(); frame.GetUpsert().GetIdentity().GetUid() != replacement {
			t.Fatalf("frame = %v, want the upsert of the new incarnation", frame)
		}
		f.expectNoMoreFrames()
	})
}

func TestFollowEmitsRemovedOnlyForTheHeldUID(t *testing.T) {
	forEachSource(t, func(t *testing.T, source identitySource) {
		f, chunks := followIdentities(t, source, DefaultWatchRecheckInterval, "fake-identity")
		held := chunks[0][0].GetIdentity().GetUid()
		source.remove("fake-identity")
		f.changed()
		if frame := f.next(); frame.GetRemoved().GetUid() != held {
			t.Fatalf("frame = %v, want removed of the held UID %s", frame, held)
		}
		f.expectNoMoreFrames()
	})
}

func TestFollowRechecksOnConfiguredIntervalWithoutNotification(t *testing.T) {
	source := &mapSource{state: map[string]*policypb.Identity{}}
	f, chunks := followIdentities(t, source, 20*time.Millisecond, "removed-identity")
	uid := chunks[0][0].GetIdentity().GetUid()
	source.remove("removed-identity")
	select {
	case frame := <-f.frames:
		if frame.GetRemoved().GetUid() != uid {
			t.Fatalf("frame = %v, want removed of %s", frame, uid)
		}
	case <-time.After(time.Second):
		t.Fatal("watch did not recover a missed notification at the configured cadence")
	}
}

func TestFollowEmitsRemovedThenUpsertAcrossPasses(t *testing.T) {
	forEachSource(t, func(t *testing.T, source identitySource) {
		f, chunks := followIdentities(t, source, DefaultWatchRecheckInterval, "fake-identity")
		held := chunks[0][0].GetIdentity().GetUid()
		source.remove("fake-identity")
		f.changed()
		if frame := f.next(); frame.GetRemoved().GetUid() != held {
			t.Fatalf("frame = %v, want removed of the held UID", frame)
		}
		replacement := source.create("fake-identity")
		f.changed()
		if frame := f.next(); frame.GetUpsert().GetIdentity().GetUid() != replacement {
			t.Fatalf("frame = %v, want upsert of the new incarnation", frame)
		}
		f.expectNoMoreFrames()
	})
}
