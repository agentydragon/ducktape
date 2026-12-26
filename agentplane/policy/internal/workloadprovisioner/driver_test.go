package workloadprovisioner

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"
)

func TestLeaderDriverRetriesUntilCanceled(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		start := time.Now()
		passes := make(chan time.Duration)
		calls := 0
		worker := Driver{
			every: 30 * time.Second,
			sweep: func(context.Context) (time.Duration, error) {
				calls++
				passes <- time.Since(start)
				switch calls {
				case 1:
					return 0, errors.New("database unavailable")
				case 2:
					return 5 * time.Second, nil
				default:
					return 0, nil
				}
			},
		}
		if !worker.NeedLeaderElection() {
			t.Fatal("controller-runtime must start the issuer only on the leader")
		}
		stopped := make(chan error, 1)
		go func() { stopped <- worker.Start(ctx) }()
		// A failed pass waits out the interval; the issuer's earlier retry overrides it.
		for _, expected := range []time.Duration{0, 30 * time.Second, 35 * time.Second} {
			if got := <-passes; got != expected {
				t.Fatalf("pass at %v, want %v", got, expected)
			}
		}
		synctest.Wait()
		cancel()
		if err := <-stopped; err != nil {
			t.Fatal(err)
		}
		if calls != 3 {
			t.Fatalf("leader cancellation allowed more work: %d passes", calls)
		}
	})
}

func TestRegistrationChangeStartsThePassAtOnce(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		start := time.Now()
		passes := make(chan time.Duration)
		wake := make(chan struct{}, 1)
		worker := Driver{
			every: 30 * time.Second,
			wake:  wake,
			sweep: func(context.Context) (time.Duration, error) {
				passes <- time.Since(start)
				return 0, nil
			},
		}
		stopped := make(chan error, 1)
		go func() { stopped <- worker.Start(ctx) }()
		if got := <-passes; got != 0 {
			t.Fatalf("first pass at %v", got)
		}
		time.Sleep(10 * time.Second)
		wake <- struct{}{}
		if got := <-passes; got != 10*time.Second {
			t.Fatalf("woken pass at %v, want 10s", got)
		}
		// The interval restarts after the woken pass.
		if got := <-passes; got != 40*time.Second {
			t.Fatalf("interval pass at %v, want 40s", got)
		}
		synctest.Wait()
		cancel()
		if err := <-stopped; err != nil {
			t.Fatal(err)
		}
	})
}

func TestCertificateReadyEventStartsThePassAtOnce(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		start := time.Now()
		passes := make(chan time.Duration)
		certificateReady := make(chan struct{}, 1)
		worker := Driver{
			every:            30 * time.Second,
			certificateReady: certificateReady,
			sweep: func(context.Context) (time.Duration, error) {
				passes <- time.Since(start)
				return 0, nil
			},
		}
		stopped := make(chan error, 1)
		go func() { stopped <- worker.Start(ctx) }()
		if got := <-passes; got != 0 {
			t.Fatalf("first pass at %v", got)
		}
		time.Sleep(10 * time.Second)
		certificateReady <- struct{}{}
		if got := <-passes; got != 10*time.Second {
			t.Fatalf("certificate-ready pass at %v, want 10s", got)
		}
		if got := <-passes; got != 40*time.Second {
			t.Fatalf("fallback pass at %v, want 40s", got)
		}
		synctest.Wait()
		cancel()
		if err := <-stopped; err != nil {
			t.Fatal(err)
		}
	})
}
