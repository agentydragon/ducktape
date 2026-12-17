package settings

import (
	"log/slog"

	"github.com/agentydragon/ducktape/agentplane/protosettings"
)

// LogLevel is the root log level; absent is INFO.
func (c Config) LogLevel() slog.Level {
	return protosettings.SlogLevel(c.Settings.GetLogLevel())
}
