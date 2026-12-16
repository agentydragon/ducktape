// Package durations resolves config.proto's durations, each set either as a google.protobuf.Duration or as the bare
// number field it replaces.
package durations

import (
	"math"
	"time"

	"github.com/agentydragon/ducktape/agentplane/notification_service/notificationconfig"
	"github.com/agentydragon/ducktape/agentplane/protosettings"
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

func FactRetention(s *notificationconfig.GitHub) time.Duration {
	return protosettings.Duration(s.GetFactRetention(), s.GetFactRetentionHours(), time.Hour)
}

// RawBodyRetention is how long raw webhook bodies are kept; zero stores none.
func RawBodyRetention(s *notificationconfig.GitHub) time.Duration {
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

// saturated caps a huge seconds setting so its time.Duration doesn't overflow.
func saturated(seconds float64) float64 {
	return min(seconds, math.MaxInt32)
}
