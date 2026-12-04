package identitystore

import (
	"context"
	"testing"
	"time"
)

func tick(t *testing.T, s *Singleton, work func(context.Context) error) bool {
	t.Helper()
	ran, err := s.Tick(t.Context(), work)
	if err != nil {
		t.Fatal(err)
	}
	return ran
}

// Two replicas contending for one lease never run the job at the same time; the lease passes on release.
func TestSingletonRunsOnOneContenderAtATime(t *testing.T) {
	store, _ := openMigrated(t)
	first := store.Singleton("job", time.Hour)
	second := store.Singleton("job", time.Hour)

	var secondRanDuringFirst bool
	ranFirst := tick(t, first, func(context.Context) error {
		// The first contender is mid-work, holding the lease.
		secondRanDuringFirst = tick(t, second, func(context.Context) error { return nil })
		return nil
	})
	if !ranFirst || secondRanDuringFirst {
		t.Fatalf("first ran = %v, second ran during the first = %v; want true, false", ranFirst, secondRanDuringFirst)
	}
	// Still held between cycles: the first renews, the second is refused.
	if tick(t, second, func(context.Context) error { return nil }) {
		t.Fatal("second ran while the first holds a live lease")
	}
	if !tick(t, first, func(context.Context) error { return nil }) {
		t.Fatal("first did not renew its own lease")
	}
	if err := first.Release(t.Context()); err != nil {
		t.Fatal(err)
	}
	if !tick(t, second, func(context.Context) error { return nil }) {
		t.Fatal("second did not take the released lease")
	}
	if tick(t, first, func(context.Context) error { return nil }) {
		t.Fatal("first ran after the second took over")
	}
}

// A separately named job has its own lease.
func TestSingletonLeasesAreIndependentByName(t *testing.T) {
	store, _ := openMigrated(t)
	if !tick(t, store.Singleton("one", time.Hour), func(context.Context) error { return nil }) ||
		!tick(t, store.Singleton("two", time.Hour), func(context.Context) error { return nil }) {
		t.Fatal("a job was refused another job's lease")
	}
}
