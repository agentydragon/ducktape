package settings

import (
	"log/slog"
	"strings"

	loglevelpb "github.com/agentydragon/ducktape/agentplane/proto/loglevel"
	"github.com/agentydragon/ducktape/agentplane/protosettings"
)

// LogLevel is the root log level: log_level, else the deprecated log_levels root entry; absent or unrecognized is INFO.
// CLEANUP(added 2026-12-17): read log_level alone once log_levels is reserved.
func (c Config) LogLevel() slog.Level {
	s := c.Settings
	if level := s.GetLogLevel(); level != loglevelpb.LogLevel_LOG_LEVEL_UNSPECIFIED {
		return protosettings.SlogLevel(level)
	}
	switch strings.ToUpper(s.GetLogLevels()["root"]) {
	case "DEBUG":
		return slog.LevelDebug
	case "WARNING", "WARN":
		return slog.LevelWarn
	case "ERROR", "CRITICAL":
		return slog.LevelError
	default:
		return slog.LevelInfo
	}
}
