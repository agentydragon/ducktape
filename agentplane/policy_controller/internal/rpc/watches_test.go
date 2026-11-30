package rpc

import (
	"context"
	"sync"
	"testing"
	"time"

	policypb "github.com/agentydragon/ducktape/agentplane/policy/v1"
)

// followedIdentities runs follow over a store the test controls and exposes the frames after the snapshot.
type followedIdentities struct {
	t      *testing.T
	mu     sync.Mutex
	state  map[string]*policypb.Identity
	wake   chan struct{}
	frames chan *policypb.WatchIdentitiesResponse
}

func followIdentities(t *testing.T, initial map[string]*policypb.Identity) *followedIdentities {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	f := &followedIdentities{t: t, state: initial, wake: make(chan struct{}, 1), frames: make(chan *policypb.WatchIdentitiesResponse, 16)}
	read := func() (map[string]*policypb.Identity, error) {
		f.mu.Lock()
		defer f.mu.Unlock()
		out := make(map[string]*policypb.Identity, len(f.state))
		for k, v := range f.state {
			out[k] = v
		}
		return out, nil
	}
	frames := watchFrames[*policypb.Identity, policypb.WatchIdentitiesResponse]{
		snapshot: func(items []*policypb.Identity) *policypb.WatchIdentitiesResponse {
			return &policypb.WatchIdentitiesResponse{Frame: &policypb.WatchIdentitiesResponse_Snapshot{Snapshot: &policypb.IdentityChunk{Identities: items}}}
		},
		complete: func() *policypb.WatchIdentitiesResponse {
			return &policypb.WatchIdentitiesResponse{Frame: &policypb.WatchIdentitiesResponse_SnapshotComplete{}}
		},
		upsert: func(item *policypb.Identity) *policypb.WatchIdentitiesResponse {
			return &policypb.WatchIdentitiesResponse{Frame: &policypb.WatchIdentitiesResponse_Upsert{Upsert: item}}
		},
		removed: func(id *policypb.PolicyResourceIdentity) *policypb.WatchIdentitiesResponse {
			return &policypb.WatchIdentitiesResponse{Frame: &policypb.WatchIdentitiesResponse_Removed{Removed: id}}
		},
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = follow(ctx, f.wake, read, func(frame *policypb.WatchIdentitiesResponse) error {
			f.frames <- frame
			return nil
		}, frames)
	}()
	t.Cleanup(func() { cancel(); <-done })
	f.next() // snapshot
	f.next() // snapshot complete
	return f
}

func (f *followedIdentities) next() *policypb.WatchIdentitiesResponse {
	f.t.Helper()
	select {
	case frame := <-f.frames:
		return frame
	case <-time.After(10 * time.Second):
		f.t.Fatal("no frame")
		return nil
	}
}

// change replaces the store and wakes one diff pass over it.
func (f *followedIdentities) change(state map[string]*policypb.Identity) {
	f.mu.Lock()
	f.state = state
	f.mu.Unlock()
	f.wake <- struct{}{}
}

// expectNoMoreFrames wakes a pass over unchanged state; being later than the previous pass, it must emit nothing.
func (f *followedIdentities) expectNoMoreFrames() {
	f.t.Helper()
	f.wake <- struct{}{}
	select {
	case frame := <-f.frames:
		f.t.Fatalf("unexpected frame %v", frame)
	case <-time.After(200 * time.Millisecond):
	}
}

func fakeIdentityMessage(name, uid string) *policypb.Identity {
	return &policypb.Identity{Identity: &policypb.PolicyResourceIdentity{Namespace: "policies", Name: name, Uid: uid}}
}

func TestFollowEmitsOnlyUpsertWhenNameGetsNewUID(t *testing.T) {
	f := followIdentities(t, map[string]*policypb.Identity{"fake-identity": fakeIdentityMessage("fake-identity", "uid-old")})
	f.change(map[string]*policypb.Identity{"fake-identity": fakeIdentityMessage("fake-identity", "uid-new")})
	if frame := f.next(); frame.GetUpsert().GetIdentity().GetUid() != "uid-new" {
		t.Fatalf("frame = %v, want upsert of uid-new", frame)
	}
	f.expectNoMoreFrames()
}

func TestFollowEmitsRemovedForAbsentName(t *testing.T) {
	f := followIdentities(t, map[string]*policypb.Identity{"fake-identity": fakeIdentityMessage("fake-identity", "uid-old")})
	f.change(map[string]*policypb.Identity{})
	if frame := f.next(); frame.GetRemoved().GetUid() != "uid-old" {
		t.Fatalf("frame = %v, want removed of uid-old", frame)
	}
	f.expectNoMoreFrames()
}

func TestFollowEmitsRemovedThenUpsertAcrossPasses(t *testing.T) {
	f := followIdentities(t, map[string]*policypb.Identity{"fake-identity": fakeIdentityMessage("fake-identity", "uid-old")})
	f.change(map[string]*policypb.Identity{})
	if frame := f.next(); frame.GetRemoved().GetUid() != "uid-old" {
		t.Fatalf("frame = %v, want removed of uid-old", frame)
	}
	f.change(map[string]*policypb.Identity{"fake-identity": fakeIdentityMessage("fake-identity", "uid-new")})
	if frame := f.next(); frame.GetUpsert().GetIdentity().GetUid() != "uid-new" {
		t.Fatalf("frame = %v, want upsert of uid-new", frame)
	}
	f.expectNoMoreFrames()
}
