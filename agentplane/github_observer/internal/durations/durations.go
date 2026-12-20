// Package durations resolves config.proto's durations, applying each absent one's default.
package durations

import (
	"math"
	"time"

	"github.com/agentydragon/ducktape/agentplane/github_observer/observerconfig"
	"github.com/agentydragon/ducktape/agentplane/protosettings"
	"google.golang.org/protobuf/types/known/durationpb"
)

func RequestTimeout(s *observerconfig.Settings) time.Duration {
	return orDefault(s.GetRequestTimeout(), 15*time.Second)
}

func DispatcherRequestTimeout(s *observerconfig.SessionDispatcher) time.Duration {
	return orDefault(s.GetRequestTimeout(), 15*time.Second)
}

// FactsKeptIndefinitely reports whether delivery facts are never cleaned up.
func FactsKeptIndefinitely(s *observerconfig.GitHub) bool {
	return s.GetRetention().GetFacts().GetIndefinite() != nil
}

// FactRetention is how long delivery facts are kept unless FactsKeptIndefinitely.
func FactRetention(s *observerconfig.GitHub) time.Duration {
	return orDefault(s.GetRetention().GetFacts().GetDuration(), 168*time.Hour)
}

// RawBodiesKeptIndefinitely reports whether raw webhook bodies are never expired.
func RawBodiesKeptIndefinitely(s *observerconfig.GitHub) bool {
	return s.GetRetention().GetRawBodies().GetIndefinite() != nil
}

// RawBodyRetention is how long raw webhook bodies are kept unless RawBodiesKeptIndefinitely; zero stores none.
func RawBodyRetention(s *observerconfig.GitHub) time.Duration {
	return orDefault(s.GetRetention().GetRawBodies().GetDuration(), 72*time.Hour)
}

// The GitHub App's durations; an absent one takes its default.

func AppRequestTimeout(app *observerconfig.GitHubApp) time.Duration {
	return orDefault(app.GetRequestTimeout(), 5*time.Second)
}

func AppFreshness(app *observerconfig.GitHubApp) time.Duration {
	return orDefault(app.GetFreshness(), 600*time.Second)
}

// AppPRRepairInterval inherits AppFreshness when unset.
func AppPRRepairInterval(app *observerconfig.GitHubApp) time.Duration {
	return orDefault(app.GetPrRepairInterval(), AppFreshness(app))
}

// AppClosedPRRepairInterval is at least an hour, and never shorter than AppPRRepairInterval, when unset.
func AppClosedPRRepairInterval(app *observerconfig.GitHubApp) time.Duration {
	return orDefault(app.GetClosedPrRepairInterval(), max(time.Hour, AppPRRepairInterval(app)))
}

func AppPRAPIRetry(app *observerconfig.GitHubApp) protosettings.Backoff {
	return protosettings.BackoffOr(app.GetPrApiRetry(), protosettings.Backoff{
		Initial: 5 * time.Second, Max: 300 * time.Second, Multiplier: 2, Jitter: 0.5, MaxAttempts: math.MaxInt,
	})
}

// AppMergeabilityRecheck defaults to 5s, 15s, 45s, then 60s, for at most 8 rechecks per head.
func AppMergeabilityRecheck(app *observerconfig.GitHubApp) protosettings.Backoff {
	return protosettings.BackoffOr(app.GetMergeabilityRecheck(), protosettings.Backoff{
		Initial: 5 * time.Second, Max: time.Minute, Multiplier: 3, MaxAttempts: 8,
	})
}

func SourceFailureRetry(s *observerconfig.Settings) protosettings.Backoff {
	return protosettings.BackoffOr(s.GetSourceFailureRetry(), protosettings.Fixed(60*time.Second))
}

func AppWebhookQueueWait(app *observerconfig.GitHubApp) time.Duration {
	return orDefault(app.GetWebhookQueueWait(), 250*time.Millisecond)
}

func AppWebhookTimeout(app *observerconfig.GitHubApp) time.Duration {
	return orDefault(app.GetWebhookTimeout(), 10*time.Second)
}

func orDefault(value *durationpb.Duration, absent time.Duration) time.Duration {
	if value == nil {
		return absent
	}
	return value.AsDuration()
}
