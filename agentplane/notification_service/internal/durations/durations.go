// Package durations resolves config.proto's durations, each set either as a google.protobuf.Duration or as the bare
// number field it replaces.
package durations

import (
	"math"
	"time"

	"github.com/agentydragon/ducktape/agentplane/notification_service/notificationconfig"
	"github.com/agentydragon/ducktape/agentplane/protosettings"
	"google.golang.org/protobuf/types/known/durationpb"
)

func RequestTimeout(s *notificationconfig.Settings) time.Duration {
	return protosettings.Duration(s.GetRequestTimeout(), saturated(s.GetRequestTimeoutS()), time.Second)
}

func ActionsRequestTimeout(s *notificationconfig.Actions) time.Duration {
	return protosettings.Duration(s.GetRequestTimeout(), saturated(s.GetRequestTimeoutS()), time.Second)
}

func DispatcherRequestTimeout(s *notificationconfig.SessionDispatcher) time.Duration {
	return protosettings.Duration(s.GetRequestTimeout(), saturated(s.GetRequestTimeoutS()), time.Second)
}

func GitHubRequestTimeout(s *notificationconfig.GitHub) time.Duration {
	return protosettings.Duration(s.GetRequestTimeout(), saturated(s.GetRequestTimeoutS()), time.Second)
}

// The retention readers below prefer retention, falling back to the deprecated fields until producers write it; the
// schema refuses mixing the forms, so with retention set the deprecated fields read as their defaults.
// CLEANUP(added 2026-12-17): read only retention once the deprecated fields are reserved.

// FactsKeptIndefinitely reports whether delivery facts are never cleaned up.
func FactsKeptIndefinitely(s *notificationconfig.GitHub) bool {
	return s.GetRetention().GetFacts().GetIndefinite() != nil || s.GetRetainFactsIndefinitely()
}

// FactRetention is how long delivery facts are kept unless FactsKeptIndefinitely.
func FactRetention(s *notificationconfig.GitHub) time.Duration {
	if retention := s.GetRetention().GetFacts().GetDuration(); retention != nil {
		return retention.AsDuration()
	}
	return protosettings.Duration(s.GetFactRetention(), s.GetFactRetentionHours(), time.Hour)
}

// RawBodiesKeptIndefinitely reports whether raw webhook bodies are never expired.
func RawBodiesKeptIndefinitely(s *notificationconfig.GitHub) bool {
	return s.GetRetention().GetRawBodies().GetIndefinite() != nil || s.GetRetainRawBodiesIndefinitely()
}

// RawBodyRetention is how long raw webhook bodies are kept unless RawBodiesKeptIndefinitely; zero stores none.
func RawBodyRetention(s *notificationconfig.GitHub) time.Duration {
	if retention := s.GetRetention().GetRawBodies().GetDuration(); retention != nil {
		return retention.AsDuration()
	}
	return protosettings.Duration(s.GetRawBodyRetention(), s.GetRawBodyRetentionHours(), time.Hour)
}

func Freshness(s *notificationconfig.GitHub) time.Duration {
	return protosettings.Duration(s.GetFreshness(), s.GetFreshnessSeconds(), time.Second)
}

// PRRepairInterval inherits Freshness when unset, for settings files from before PR repair.
func PRRepairInterval(s *notificationconfig.GitHub) time.Duration {
	if s.GetPrRepairInterval() == nil && s.PrRepairIntervalSeconds == nil {
		return Freshness(s)
	}
	return protosettings.Duration(s.GetPrRepairInterval(), s.GetPrRepairIntervalSeconds(), time.Second)
}

func WebhookQueueWait(s *notificationconfig.GitHub) time.Duration {
	return protosettings.Duration(s.GetWebhookQueueWait(), s.GetWebhookQueueWaitMs(), time.Millisecond)
}

func WebhookTimeout(s *notificationconfig.GitHub) time.Duration {
	return protosettings.Duration(s.GetWebhookTimeout(), s.GetWebhookTimeoutMs(), time.Millisecond)
}

// The GitHub App's durations; an absent one takes the default its deprecated flat field had.

func AppRequestTimeout(app *notificationconfig.GitHubApp) time.Duration {
	return orDefault(app.GetRequestTimeout(), 5*time.Second)
}

func AppFreshness(app *notificationconfig.GitHubApp) time.Duration {
	return orDefault(app.GetFreshness(), 600*time.Second)
}

// AppPRRepairInterval inherits AppFreshness when unset.
func AppPRRepairInterval(app *notificationconfig.GitHubApp) time.Duration {
	return orDefault(app.GetPrRepairInterval(), AppFreshness(app))
}

func AppWebhookQueueWait(app *notificationconfig.GitHubApp) time.Duration {
	return orDefault(app.GetWebhookQueueWait(), 250*time.Millisecond)
}

func AppWebhookTimeout(app *notificationconfig.GitHubApp) time.Duration {
	return orDefault(app.GetWebhookTimeout(), 10*time.Second)
}

func orDefault(value *durationpb.Duration, absent time.Duration) time.Duration {
	if value == nil {
		return absent
	}
	return value.AsDuration()
}

// saturated caps a huge seconds setting so its time.Duration doesn't overflow.
func saturated(seconds float64) float64 {
	return min(seconds, math.MaxInt32)
}
