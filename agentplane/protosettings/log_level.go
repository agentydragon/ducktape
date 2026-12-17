package protosettings

import (
	"log/slog"

	loglevelpb "github.com/agentydragon/ducktape/agentplane/proto/loglevel"
)

// SlogLevel maps a settings LogLevel to slog; LOG_LEVEL_UNSPECIFIED is INFO.
func SlogLevel(level loglevelpb.LogLevel) slog.Level {
	switch level {
	case loglevelpb.LogLevel_LOG_LEVEL_DEBUG:
		return slog.LevelDebug
	case loglevelpb.LogLevel_LOG_LEVEL_WARNING:
		return slog.LevelWarn
	case loglevelpb.LogLevel_LOG_LEVEL_ERROR:
		return slog.LevelError
	default:
		return slog.LevelInfo
	}
}
