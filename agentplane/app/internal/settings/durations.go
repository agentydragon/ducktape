package settings

import (
	"time"

	"github.com/agentydragon/ducktape/agentplane/protosettings"
)

// The settings' durations, each from its Duration field or the deprecated bare-number field beside it.

func (c Config) NotificationsRequestTimeout() time.Duration {
	s := c.Settings
	return protosettings.Duration(s.GetNotificationsRequestTimeout(), seconds(s.GetNotificationsRequestTimeoutS()))
}

func (c Config) SessionDispatcherRequestTimeout() time.Duration {
	s := c.Settings
	return protosettings.Duration(s.GetSessionDispatcherRequestTimeout(), seconds(s.GetSessionDispatcherRequestTimeoutS()))
}

func (c Config) HistoryServiceRequestTimeout() time.Duration {
	s := c.Settings
	return protosettings.Duration(s.GetHistoryServiceRequestTimeout(), seconds(s.GetHistoryServiceRequestTimeoutS()))
}

func (c Config) EnvironmentServiceRequestTimeout() time.Duration {
	peer := c.Settings.GetEnvironmentService()
	return protosettings.Duration(peer.GetRequestTimeout(), seconds(peer.GetRequestTimeoutS()))
}

func (c Config) SystemStatusTimeout() time.Duration {
	s := c.Settings
	return protosettings.Duration(s.GetSystemStatusTimeout(), time.Duration(s.GetSystemStatusTimeoutS())*time.Second)
}

func (c Config) HTTPReadHeaderTimeout() time.Duration {
	s := c.Settings
	return protosettings.Duration(s.GetHttpReadHeaderTimeout(), time.Duration(s.GetHttpReadHeaderTimeoutS())*time.Second)
}

func (c Config) EgressAdminRequestTimeout() time.Duration {
	s := c.Settings
	return protosettings.Duration(s.GetEgressAdminRequestTimeout(), seconds(s.GetEgressAdminTimeout()))
}

func (c Config) ShutdownDrainTimeout() time.Duration {
	s := c.Settings
	return protosettings.Duration(s.GetShutdownDrainTimeout(), time.Duration(s.GetShutdownTimeout())*time.Second)
}

// IdleSuspendAfter is the Sandbox form's initial idle suspension time; false starts it at never.
func (c Config) IdleSuspendAfter() (time.Duration, bool) {
	defaults := c.Settings.GetNewSandboxDefaults()
	if defaults.GetIdleSuspendAfter() == nil && defaults.IdleSuspendAfterSeconds == nil {
		return 0, false
	}
	return protosettings.Duration(
		defaults.GetIdleSuspendAfter(), time.Duration(defaults.GetIdleSuspendAfterSeconds())*time.Second,
	), true
}

func seconds(value float64) time.Duration { return time.Duration(value * float64(time.Second)) }
