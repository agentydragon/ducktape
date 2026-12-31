package rpc

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/policy/api/policypb"
	"github.com/agentydragon/ducktape/agentplane/policy/internal/identitystore"
)

// followed exposes frames from the real database view. Tests control when the next diff runs.
type followed struct {
	t      *testing.T
	store  *identitystore.Store
	wake   chan struct{}
	frames chan *policypb.WatchIdentitiesResponse
}

func (f *followed) create(name string) string {
	f.t.Helper()
	record, err := f.store.Create(f.t.Context(), name, "test", nil, nil)
	if err != nil {
		f.t.Fatal(err)
	}
	return record.UID.String()
}

func (f *followed) remove(name string) {
	f.t.Helper()
	record, err := f.store.Get(f.t.Context(), name)
	if err == nil {
		_, err = f.store.Delete(f.t.Context(), name, record.UID, false)
	}
	if err != nil {
		f.t.Fatal(err)
	}
}

func followIdentities(t *testing.T, names ...string) (*followed, []*policypb.Identity) {
	t.Helper()
	store, err := identitystore.Open(t.Context(), integrationDatabase.Clone(t), 4)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	f := &followed{t: t, store: store, wake: make(chan struct{}), frames: make(chan *policypb.WatchIdentitiesResponse, 16)}
	for _, name := range names {
		f.create(name)
	}
	ctx, cancel := context.WithCancel(t.Context())
	view := &identityView{ctx: ctx, store: store, namespace: policyNS}
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = follow(ctx, f.wake, view.read, func(frame *policypb.WatchIdentitiesResponse) error {
			f.frames <- frame
			return nil
		}, view.frames())
	}()
	t.Cleanup(func() { cancel(); <-done })
	var opening []*policypb.Identity
	for {
		frame := f.next()
		if frame.GetCaughtUp() != nil {
			return f, opening
		}
		if frame.GetUpsert() == nil {
			t.Fatalf("opening frame = %v, want an upsert", frame)
		}
		opening = append(opening, frame.GetUpsert())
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

// The unbuffered wake is received only once the previous diff has emitted all its frames.
func (f *followed) changed() {
	f.t.Helper()
	select {
	case f.wake <- struct{}{}:
	case <-time.After(10 * time.Second):
		f.t.Fatal("watch did not request another change")
	}
}

func (f *followed) expectNoMoreFrames() {
	f.t.Helper()
	f.changed()
	f.changed() // Wait for a full pass over the unchanged state.
	select {
	case frame := <-f.frames:
		f.t.Fatalf("unexpected frame %v", frame)
	default:
	}
}

func TestFollowOpensWithOneUpsertPerIdentityByName(t *testing.T) {
	_, opening := followIdentities(t, "test-c", "test-a", "test-b")
	var names []string
	for _, identity := range opening {
		names = append(names, identity.GetIdentity().GetName())
	}
	if want := []string{"test-a", "test-b", "test-c"}; !slices.Equal(names, want) {
		t.Fatalf("opening upserts = %v, want %v", names, want)
	}
}

func TestFollowEmitsOnlyUpsertWhenNameGetsNewUID(t *testing.T) {
	f, _ := followIdentities(t, "fake-identity")
	f.remove("fake-identity")
	replacement := f.create("fake-identity")
	f.changed()
	if frame := f.next(); frame.GetUpsert().GetIdentity().GetUid() != replacement {
		t.Fatalf("frame = %v, want the upsert of the new incarnation", frame)
	}
	f.expectNoMoreFrames()
}

func TestFollowEmitsRemovedOnlyForTheHeldUID(t *testing.T) {
	f, opening := followIdentities(t, "fake-identity")
	held := opening[0].GetIdentity().GetUid()
	f.remove("fake-identity")
	f.changed()
	if frame := f.next(); frame.GetRemoved().GetUid() != held {
		t.Fatalf("frame = %v, want removed of the held UID %s", frame, held)
	}
	f.expectNoMoreFrames()
}

func TestFollowEmitsRemovedThenUpsertAcrossPasses(t *testing.T) {
	f, opening := followIdentities(t, "fake-identity")
	held := opening[0].GetIdentity().GetUid()
	f.remove("fake-identity")
	f.changed()
	if frame := f.next(); frame.GetRemoved().GetUid() != held {
		t.Fatalf("frame = %v, want removed of the held UID", frame)
	}
	replacement := f.create("fake-identity")
	f.changed()
	if frame := f.next(); frame.GetUpsert().GetIdentity().GetUid() != replacement {
		t.Fatalf("frame = %v, want upsert of the new incarnation", frame)
	}
	f.expectNoMoreFrames()
}
