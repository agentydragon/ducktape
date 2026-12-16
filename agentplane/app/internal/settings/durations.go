package settings

import (
	"time"

	"github.com/agentydragon/ducktape/agentplane/protosettings"
)

// The settings' durations, each from its Duration field or the deprecated bare-number field beside it.

func (c Config) NotificationsRequestTimeout() time.Duration {
	s := c.Settings
	return protosettings.Duration(s.GetNotificationsRequestTimeout(), s.GetNotificationsRequestTimeoutS(), time.Second)
}

func (c Config) SessionDispatcherRequestTimeout() time.Duration {
	s := c.Settings
	return protosettings.Duration(s.GetSessionDispatcherRequestTimeout(), s.GetSessionDispatcherRequestTimeoutS(), time.Second)
}

func (c Config) HistoryServiceRequestTimeout() time.Duration {
	s := c.Settings
	return protosettings.Duration(s.GetHistoryServiceRequestTimeout(), s.GetHistoryServiceRequestTimeoutS(), time.Second)
}

func (c Config) EnvironmentServiceRequestTimeout() time.Duration {
	peer := c.Settings.GetEnvironmentService()
	return protosettings.Duration(peer.GetRequestTimeout(), peer.GetRequestTimeoutS(), time.Second)
}

func (c Config) SystemStatusTimeout() time.Duration {
	s := c.Settings
	return protosettings.Duration(s.GetSystemStatusTimeout(), s.GetSystemStatusTimeoutS(), time.Second)
}

func (c Config) HTTPReadHeaderTimeout() time.Duration {
	s := c.Settings
	return protosettings.Duration(s.GetHttpReadHeaderTimeout(), s.GetHttpReadHeaderTimeoutS(), time.Second)
}

func (c Config) EgressAdminRequestTimeout() time.Duration {
	s := c.Settings
	return protosettings.Duration(s.GetEgressAdminRequestTimeout(), s.GetEgressAdminTimeout(), time.Second)
}

func (c Config) ShutdownDrainTimeout() time.Duration {
	s := c.Settings
	return protosettings.Duration(s.GetShutdownDrainTimeout(), s.GetShutdownTimeout(), time.Second)
}

// IdleSuspendAfter is the Sandbox form's initial idle suspension time; false starts it at never.
func (c Config) IdleSuspendAfter() (time.Duration, bool) {
	defaults := c.Settings.GetNewSandboxDefaults()
	if defaults.GetIdleSuspendAfter() == nil && defaults.IdleSuspendAfterSeconds == nil {
		return 0, false
	}
	return protosettings.Duration(defaults.GetIdleSuspendAfter(), defaults.GetIdleSuspendAfterSeconds(), time.Second), true
}
