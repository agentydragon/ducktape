package backoff

import (
	"math"
	"math/rand/v2"
	"time"

	backoffpb "github.com/agentydragon/ducktape/agentplane/proto/backoff"
)

// Backoff is an ExponentialBackoff setting. Its delays are stateless functions of the retry count or of the wait
// so far, so callers that keep that state in a database row can use them across processes.
type Backoff struct {
	Initial, Max       time.Duration
	Multiplier, Jitter float64
	// MaxAttempts is math.MaxInt when retries are unlimited.
	MaxAttempts int
}

// Fixed always waits d.
func Fixed(d time.Duration) Backoff {
	return Backoff{Initial: d, Max: d, Multiplier: 1, MaxAttempts: math.MaxInt}
}

// Or returns setting, or fallback when the setting is absent.
func Or(setting *backoffpb.ExponentialBackoff, fallback Backoff) Backoff {
	if setting == nil {
		return fallback
	}
	return From(setting)
}

// From reads a required setting.
func From(setting *backoffpb.ExponentialBackoff) Backoff {
	attempts := math.MaxInt
	if setting.MaxAttempts != nil {
		attempts = int(setting.GetMaxAttempts())
	}
	return Backoff{
		Initial:     setting.GetInitial().AsDuration(),
		Max:         setting.GetMax().AsDuration(),
		Multiplier:  float64(setting.GetMultiplier()),
		Jitter:      float64(setting.GetJitter()),
		MaxAttempts: attempts,
	}
}

// Attempt is the delay before retry n, counting from 0, and whether that retry is allowed.
func (b Backoff) Attempt(n int) (time.Duration, bool) {
	return b.jittered(min(float64(b.Initial)*math.Pow(b.Multiplier, float64(n)), float64(b.Max))), n < b.MaxAttempts
}

// AfterWait is the delay for a caller that has waited since its first failure: Multiplier-1 times that wait, so the
// total wait grows by Multiplier per retry, kept within [Initial, Max]. It ignores MaxAttempts.
func (b Backoff) AfterWait(waited time.Duration) time.Duration {
	return b.jittered(min(max(float64(waited)*(b.Multiplier-1), float64(b.Initial)), float64(b.Max)))
}

func (b Backoff) jittered(delay float64) time.Duration {
	return time.Duration(delay * (1 - b.Jitter*rand.Float64()))
}
