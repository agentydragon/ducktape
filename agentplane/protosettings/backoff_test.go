package protosettings

import (
	"math"
	"testing"
	"time"

	backoffpb "github.com/agentydragon/ducktape/agentplane/proto/backoff"
	"google.golang.org/protobuf/types/known/durationpb"
)

func TestBackoffAttemptGrowsToMaxAndStopsAtMaxAttempts(t *testing.T) {
	attempts := int32(5)
	b := BackoffOr(&backoffpb.ExponentialBackoff{
		Initial: durationpb.New(5 * time.Second), Max: durationpb.New(time.Minute),
		Multiplier: new(float32(3)), MaxAttempts: &attempts,
	}, Backoff{})
	want := []time.Duration{5 * time.Second, 15 * time.Second, 45 * time.Second, time.Minute, time.Minute}
	for n, delay := range want {
		if got, ok := b.Attempt(n); got != delay || !ok {
			t.Fatalf("Attempt(%d) = %v, %v; want %v, true", n, got, ok, delay)
		}
	}
	if _, ok := b.Attempt(len(want)); ok {
		t.Fatalf("Attempt(%d) allowed past max_attempts", len(want))
	}
}

func TestBackoffAbsentMaxAttemptsIsUnlimitedAndAbsentSettingIsFallback(t *testing.T) {
	b := BackoffOr(&backoffpb.ExponentialBackoff{Initial: durationpb.New(time.Second), Max: durationpb.New(time.Second)}, Backoff{})
	if _, ok := b.Attempt(1_000_000); !ok || b.MaxAttempts != math.MaxInt {
		t.Fatalf("absent max_attempts limited retries: %+v", b)
	}
	if b.Multiplier != 2 {
		t.Fatalf("multiplier = %v, want the proto default 2", b.Multiplier)
	}
	fallback := Backoff{Initial: time.Second, Max: time.Minute, Multiplier: 2, MaxAttempts: 3}
	if got := BackoffOr(nil, fallback); got != fallback {
		t.Fatalf("BackoffOr(nil) = %+v, want %+v", got, fallback)
	}
}

func TestBackoffAfterWaitGrowsWithTheWaitWithinBounds(t *testing.T) {
	b := Backoff{Initial: 5 * time.Second, Max: 300 * time.Second, Multiplier: 2, MaxAttempts: math.MaxInt}
	for _, c := range []struct{ waited, want time.Duration }{
		{0, 5 * time.Second}, {20 * time.Second, 20 * time.Second}, {time.Hour, 300 * time.Second},
	} {
		if got := b.AfterWait(c.waited); got != c.want {
			t.Fatalf("AfterWait(%v) = %v, want %v", c.waited, got, c.want)
		}
	}
}

func TestBackoffJitterOnlyShortensWithinItsFraction(t *testing.T) {
	b := Backoff{Initial: 100 * time.Second, Max: 100 * time.Second, Multiplier: 1, Jitter: 0.5, MaxAttempts: math.MaxInt}
	seen := map[time.Duration]bool{}
	for range 50 {
		got, _ := b.Attempt(0)
		if got < 50*time.Second || got > 100*time.Second {
			t.Fatalf("jittered delay %v outside [50s, 100s]", got)
		}
		seen[got] = true
	}
	if len(seen) < 10 {
		t.Fatalf("jitter produced only %d distinct delays", len(seen))
	}
}
