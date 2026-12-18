package settings

import (
	"time"

	"github.com/agentydragon/ducktape/agentplane/protosettings"
)

// The settings' durations; config.proto states each default.

func (c Config) SessionDispatcherRequestTimeout() time.Duration {
	return protosettings.DurationOr(c.Settings.GetSessionDispatcherRequestTimeout(), 20*time.Second)
}

func (c Config) HistoryServiceRequestTimeout() time.Duration {
	return protosettings.DurationOr(c.Settings.GetHistoryServiceRequestTimeout(), 20*time.Second)
}

// EnvironmentServiceRequestTimeout is required whenever environment_service is set.
func (c Config) EnvironmentServiceRequestTimeout() time.Duration {
	return c.Settings.GetEnvironmentService().GetRequestTimeout().AsDuration()
}

func (c Config) SystemStatusTimeout() time.Duration {
	return protosettings.DurationOr(c.Settings.GetSystemStatusTimeout(), 5*time.Second)
}

func (c Config) HTTPReadHeaderTimeout() time.Duration {
	return protosettings.DurationOr(c.Settings.GetHttpReadHeaderTimeout(), 10*time.Second)
}

func (c Config) EgressAdminRequestTimeout() time.Duration {
	return protosettings.DurationOr(c.Settings.GetEgressAdminRequestTimeout(), 5*time.Second)
}

func (c Config) ShutdownDrainTimeout() time.Duration {
	return protosettings.DurationOr(c.Settings.GetShutdownDrainTimeout(), 5*time.Second)
}

// IdleSuspendAfter is the Sandbox form's initial idle suspension time; false starts it at never.
func (c Config) IdleSuspendAfter() (time.Duration, bool) {
	defaults := c.Settings.GetNewSandboxDefaults()
	return protosettings.OptionalDuration(defaults.GetIdleSuspendAfter(), defaults.IdleSuspendAfterSeconds, time.Second)
}
