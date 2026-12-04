package workloadprovisioner

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"
)

// Embed the interface so the scheduler test can carry a distinct inventory without a fake issuer.
type schedulerInventory struct{ AuthorityRecords }

func TestLeaderDriverDiscoversAuthorityAndRetriesUntilCanceled(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		start := time.Now()
		opens := make(chan time.Duration)
		sweeps := make(chan AuthorityRecords)
		inventory := &schedulerInventory{}
		laterInventory := &schedulerInventory{}
		calls := 0
		worker := Driver{
			every: 30 * time.Second,
			open: func(context.Context) (AuthorityRecords, error) {
				calls++
				opens <- time.Since(start)
				switch calls {
				case 1:
					return nil, nil // native authority: no provisioning
				case 2:
					return nil, errors.New("database unavailable")
				case 3:
					return inventory, nil
				default:
					return laterInventory, nil
				}
			},
			sweep: func(_ context.Context, records AuthorityRecords) (time.Duration, error) {
				sweeps <- records
				if records == inventory {
					return 5 * time.Second, nil
				}
				return 0, nil
			},
		}
		if !worker.NeedLeaderElection() {
			t.Fatal("controller-runtime must start the issuer only on the leader")
		}
		stopped := make(chan error, 1)
		go func() { stopped <- worker.Start(ctx) }()
		for _, expected := range []time.Duration{0, 30 * time.Second, 60 * time.Second} {
			if got := <-opens; got != expected {
				t.Fatalf("opened inventory at %v, want %v", got, expected)
			}
		}
		if got := <-sweeps; got != inventory {
			t.Fatal("first sweep did not use the active inventory")
		}
		if got := <-opens; got != 65*time.Second {
			t.Fatalf("issuer retry fired at %v, want 65s", got)
		}
		if got := <-sweeps; got != laterInventory {
			t.Fatal("retry did not reopen the active inventory")
		}
		synctest.Wait()
		cancel()
		if err := <-stopped; err != nil {
			t.Fatal(err)
		}
		if calls != 4 {
			t.Fatalf("leader cancellation allowed more work: %d opens", calls)
		}
	})
}
