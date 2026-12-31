package identitycache

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/identity/auth"
)

// A WaitAfter loop must end on the final version and state however writers interleave with it.
func TestWaitAfterLosesNoChangeUnderConcurrentWriters(t *testing.T) {
	const writers, names = 8, 20
	cache, fake, _ := start(t, time.Minute)
	send(open(fake), opening()...)
	if err := cache.WaitCurrent(t.Context()); err != nil {
		t.Fatal(err)
	}
	// What the stream applier does for one frame; concurrent callers stand in for interleaved bumps.
	write := func(edit func(map[string]identityRecord)) { cache.apply(true, nil, edit) }

	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	type observed struct {
		last  Snapshot
		count int
		err   error
	}
	results := make(chan observed, 4)
	for range cap(results) {
		go func() {
			var result observed
			for version := uint64(0); ; {
				snap, err := cache.WaitAfter(ctx, version)
				if err != nil {
					result.err = err
					break
				}
				if snap.Version <= version {
					result.err = fmt.Errorf("WaitAfter(%d) returned version %d", version, snap.Version)
					break
				}
				version, result.last = snap.Version, snap
				listed, _ := snap.List()
				result.count = len(listed)
				if _, ok, _ := snap.Lookup("last-write"); ok {
					break
				}
			}
			results <- result
		}()
	}

	var group sync.WaitGroup
	for writer := range writers {
		group.Go(func() {
			for n := range names {
				name := fmt.Sprintf("agent-%d-%d", writer, n)
				write(func(view map[string]identityRecord) {
					view[name] = identityRecord{Identity: auth.Identity{Name: name, UID: "uid-" + name}}
				})
			}
			for n := 1; n < names; n += 2 {
				name := fmt.Sprintf("agent-%d-%d", writer, n)
				write(func(view map[string]identityRecord) { delete(view, name) })
			}
		})
	}
	group.Wait()
	// The last write: waiters stop once they see it, which must be the final version.
	write(func(view map[string]identityRecord) {
		view["last-write"] = identityRecord{Identity: auth.Identity{Name: "last-write", UID: "uid-last"}}
	})

	final := cache.Snapshot()
	for range cap(results) {
		result := <-results
		if result.err != nil {
			t.Fatal(result.err)
		}
		if result.last.Version != final.Version || result.count != writers*names/2+1 {
			t.Fatalf("waiter ended at version %d with %d Identities, want version %d with %d", result.last.Version, result.count, final.Version, writers*names/2+1)
		}
	}
}

func TestGraceExpiryBumpsTheVersionAndWakesWaitersWithAStaleSnapshot(t *testing.T) {
	cache, fake := startOn(t, 50*time.Millisecond, time.Now)
	session := open(fake)
	send(session, opening(identity("fake-agent", "uid-1"))...)
	if err := cache.WaitCurrent(t.Context()); err != nil {
		t.Fatal(err)
	}
	current := cache.Snapshot()
	woken := make(chan Snapshot, 1)
	go func() {
		snap, err := cache.WaitAfter(t.Context(), current.Version)
		if err != nil {
			t.Error(err)
		}
		woken <- snap
	}()
	close(session) // The stream breaks and no replacement session opens.
	snap := <-woken
	if snap.Version <= current.Version {
		t.Fatalf("version %d after expiry, want above %d", snap.Version, current.Version)
	}
	if _, _, err := snap.Lookup("fake-agent"); !errors.Is(err, ErrStale) {
		t.Fatalf("woken snapshot: %v, want ErrStale", err)
	}
	if _, err := snap.List(); !errors.Is(err, ErrStale) {
		t.Fatalf("woken snapshot list: %v, want ErrStale", err)
	}
	if _, ok, err := current.Lookup("fake-agent"); err != nil || !ok {
		t.Fatalf("earlier snapshot: %v %v, want it unchanged", ok, err)
	}
}

func TestReconnectWithIdenticalContentDoesNotBumpTheVersion(t *testing.T) {
	cache, fake, _ := start(t, time.Minute)
	first := open(fake)
	send(first, opening(identity("fake-agent", "uid-1"), identity("other-agent", "uid-2"))...)
	if err := cache.WaitCurrent(t.Context()); err != nil {
		t.Fatal(err)
	}
	before := cache.Snapshot()
	close(first)
	second := open(fake)
	// Neither the identical opening nor an identical upsert changes the view; the new Identity does, and frames
	// apply in order, so seeing it means the earlier frames were applied.
	send(second, opening(identity("fake-agent", "uid-1"), identity("other-agent", "uid-2"))...)
	send(second, upsert(identity("fake-agent", "uid-1")), upsert(identity("new-agent", "uid-3")))
	waitForSnapshot(t, cache, "the new Identity", func(view Snapshot) bool { _, ok, _ := view.Lookup("new-agent"); return ok })
	if after := cache.Snapshot(); after.Version != before.Version+1 {
		t.Fatalf("version %d, want %d: only the new Identity bumps it", after.Version, before.Version+1)
	}
	// A reconnect with different content does bump it.
	close(second)
	third := open(fake)
	send(third, opening(identity("fake-agent", "uid-1"))...)
	waitForSnapshot(t, cache, "the changed resync", func(view Snapshot) bool { _, ok, err := view.Lookup("other-agent"); return err == nil && !ok })
	if cache.Snapshot().Version <= before.Version+1 {
		t.Fatal("an opening with different content did not bump the version")
	}
}

func TestSnapshotIsStaleBeforeTheFirstSnapshotAndAfterGraceAndStaysImmutable(t *testing.T) {
	cache, fake, fakeClock := start(t, 10*time.Second)
	initial := cache.Snapshot()
	if initial.Version != 1 {
		t.Fatalf("initial version %d, want 1", initial.Version)
	}
	if _, _, err := initial.Lookup("fake-agent"); !errors.Is(err, ErrStale) {
		t.Fatalf("before any opening: %v, want ErrStale", err)
	}
	session := open(fake)
	send(session, opening(identity("fake-agent", "uid-1"))...)
	if err := cache.WaitCurrent(t.Context()); err != nil {
		t.Fatal(err)
	}
	current := cache.Snapshot()
	close(session)
	open(fake) // The next watch cannot start until the prior watch has recorded the break.
	if within := cache.Snapshot(); within.Version != current.Version {
		t.Fatalf("version moved within grace: %d, want %d", within.Version, current.Version)
	}
	fakeClock.advance(10 * time.Second)
	expired := cache.Snapshot()
	if _, _, err := expired.Lookup("fake-agent"); !errors.Is(err, ErrStale) || expired.Version <= current.Version {
		t.Fatalf("after grace: %v at version %d, want ErrStale above %d", err, expired.Version, current.Version)
	}
	if _, ok, err := current.Lookup("fake-agent"); err != nil || !ok {
		t.Fatalf("earlier snapshot: %v %v, want it unchanged", ok, err)
	}
}

func TestWaitAfterReturnsAtOnceForANewerVersionAndEndsWithItsContext(t *testing.T) {
	cache, _, _ := start(t, time.Minute)
	if snap, err := cache.WaitAfter(t.Context(), 0); err != nil || snap.Version != 1 {
		t.Fatalf("WaitAfter(0) = version %d, %v, want version 1", snap.Version, err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := cache.WaitAfter(ctx, 1); !errors.Is(err, context.Canceled) {
		t.Fatalf("got %v, want context.Canceled", err)
	}
}

func TestWaitForCreatedAndGoneAcrossAReplacementAndADelete(t *testing.T) {
	cache, fake, _ := start(t, time.Minute)
	session := open(fake)
	send(session, opening(identity("fake-agent", "uid-old"))...)
	if err := cache.WaitFor(t.Context(), Created(identity("fake-agent", "uid-old"))); err != nil {
		t.Fatal(err)
	}
	if err := cache.WaitFor(t.Context(), Gone("uid-other")); err != nil {
		t.Fatalf("an incarnation the view never held is already gone: %v", err)
	}

	created, gone := make(chan error, 1), make(chan error, 1)
	go func() { created <- cache.WaitFor(t.Context(), Created(identity("fake-agent", "uid-new"))) }()
	go func() { gone <- cache.WaitFor(t.Context(), Gone("uid-old")) }()
	// The replacement arrives as one upsert, with no removal of the old incarnation.
	send(session, upsert(identity("fake-agent", "uid-new")))
	if err := <-created; err != nil {
		t.Fatal(err)
	}
	if err := <-gone; err != nil {
		t.Fatal(err)
	}

	deleted := make(chan error, 1)
	go func() { deleted <- cache.WaitFor(t.Context(), Gone("uid-new")) }()
	send(session, removed("fake-agent", "uid-new"))
	if err := <-deleted; err != nil {
		t.Fatal(err)
	}
}

func TestWaitForRejectsAnIdentityThatCanNeverBeCreated(t *testing.T) {
	cache, _, _ := start(t, time.Minute)
	if err := cache.WaitFor(t.Context(), Created(identity("fake-agent", ""))); err == nil {
		t.Fatal("Created without a UID returned nil")
	}
}

func TestWaitForKeepsWaitingWhileTheViewIsStale(t *testing.T) {
	cache, fake, _ := start(t, time.Minute)
	session := open(fake)
	short, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
	defer cancel()
	// Gone would hold trivially on an empty view, but a stale view cannot say the name is absent.
	if err := cache.WaitFor(short, Gone("uid-1")); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("on a stale view: %v, want context.DeadlineExceeded", err)
	}
	waited := make(chan error, 1)
	go func() { waited <- cache.WaitFor(t.Context(), Gone("uid-1")) }()
	send(session, opening()...)
	if err := <-waited; err != nil {
		t.Fatal(err)
	}
}
