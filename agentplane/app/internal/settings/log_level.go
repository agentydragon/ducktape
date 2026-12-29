package settings

import (
	"log/slog"

	"github.com/agentydragon/ducktape/agentplane/protosettings/loglevel"
)

// LogLevel is the root log level; absent is INFO.
func (c Config) LogLevel() slog.Level {
	return loglevel.Slog(c.Settings.GetLogLevel())
}
