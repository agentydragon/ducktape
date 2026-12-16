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
	return protosettings.Duration(s.GetRequestTimeout(), seconds(s.GetRequestTimeoutS()))
}

func ActionsRequestTimeout(s *notificationconfig.Actions) time.Duration {
	return protosettings.Duration(s.GetRequestTimeout(), seconds(s.GetRequestTimeoutS()))
}

func DispatcherRequestTimeout(s *notificationconfig.SessionDispatcher) time.Duration {
	return protosettings.Duration(s.GetRequestTimeout(), seconds(s.GetRequestTimeoutS()))
}

func GitHubRequestTimeout(s *notificationconfig.GitHub) time.Duration {
	return protosettings.Duration(s.GetRequestTimeout(), seconds(s.GetRequestTimeoutS()))
}

func FactRetention(s *notificationconfig.GitHub) time.Duration {
	return protosettings.Duration(s.GetFactRetention(), time.Duration(s.GetFactRetentionHours())*time.Hour)
}

// RawBodyRetention is how long raw webhook bodies are kept; zero stores none.
func RawBodyRetention(s *notificationconfig.GitHub) time.Duration {
	return protosettings.Duration(s.GetRawBodyRetention(), time.Duration(s.GetRawBodyRetentionHours())*time.Hour)
}

func Freshness(s *notificationconfig.GitHub) time.Duration {
	return protosettings.Duration(s.GetFreshness(), time.Duration(s.GetFreshnessSeconds())*time.Second)
}

// PRRepairInterval inherits Freshness when unset, for settings files from before PR repair.
func PRRepairInterval(s *notificationconfig.GitHub) time.Duration {
	legacy := Freshness(s)
	if s.PrRepairIntervalSeconds != nil {
		legacy = time.Duration(s.GetPrRepairIntervalSeconds()) * time.Second
	}
	return protosettings.Duration(s.GetPrRepairInterval(), legacy)
}

func WebhookQueueWait(s *notificationconfig.GitHub) time.Duration {
	return protosettings.Duration(s.GetWebhookQueueWait(), time.Duration(s.GetWebhookQueueWaitMs())*time.Millisecond)
}

func WebhookTimeout(s *notificationconfig.GitHub) time.Duration {
	return protosettings.Duration(s.GetWebhookTimeout(), time.Duration(s.GetWebhookTimeoutMs())*time.Millisecond)
}

// seconds saturates a huge setting instead of overflowing time.Duration.
func seconds(value float64) time.Duration {
	return time.Duration(min(value, math.MaxInt32) * float64(time.Second))
}
