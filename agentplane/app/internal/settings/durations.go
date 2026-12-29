package settings

import "time"

// The settings' durations.

func (c Config) SessionDispatcherRequestTimeout() time.Duration {
	return c.Settings.GetSessionDispatcherRequestTimeout().AsDuration()
}

func (c Config) HistoryServiceRequestTimeout() time.Duration {
	return c.Settings.GetHistoryServiceRequestTimeout().AsDuration()
}

// EnvironmentServiceRequestTimeout is required whenever environment_service is set.
func (c Config) EnvironmentServiceRequestTimeout() time.Duration {
	return c.Settings.GetEnvironmentService().GetRequestTimeout().AsDuration()
}

func (c Config) SystemStatusTimeout() time.Duration {
	return c.Settings.GetSystemStatusTimeout().AsDuration()
}

func (c Config) HTTPReadHeaderTimeout() time.Duration {
	return c.Settings.GetHttpReadHeaderTimeout().AsDuration()
}

func (c Config) EgressAdminRequestTimeout() time.Duration {
	return c.Settings.GetEgressAdminRequestTimeout().AsDuration()
}

func (c Config) ShutdownDrainTimeout() time.Duration {
	return c.Settings.GetShutdownDrainTimeout().AsDuration()
}

// IdleSuspendAfter is the Environment form's initial idle suspension time; false starts it at never.
func (c Config) IdleSuspendAfter() (time.Duration, bool) {
	idle := c.Settings.GetNewEnvironmentDefaults().GetIdleSuspendAfter()
	if idle == nil {
		return 0, false
	}
	return idle.AsDuration(), true
}
