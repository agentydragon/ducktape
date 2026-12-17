package settings

import (
	"log/slog"
	"slices"
	"testing"
)

func TestLogLevel(t *testing.T) {
	for _, tc := range []struct {
		level string
		want  slog.Level
	}{
		{"LOG_LEVEL_DEBUG", slog.LevelDebug},
		{"LOG_LEVEL_INFO", slog.LevelInfo},
		{"LOG_LEVEL_WARNING", slog.LevelWarn},
		{"LOG_LEVEL_ERROR", slog.LevelError},
	} {
		settings := requiredSettings()
		settings["log_level"] = tc.level
		writeSettings(t, settings)
		c, err := Load()
		if err != nil {
			t.Fatal(err)
		}
		if got := c.LogLevel(); got != tc.want {
			t.Errorf("%s read as %v, want %v", tc.level, got, tc.want)
		}
	}
	writeSettings(t, requiredSettings())
	if c, err := Load(); err != nil || c.LogLevel() != slog.LevelInfo {
		t.Errorf("absent log level read as %v, %v; want INFO", c.LogLevel(), err)
	}
	for _, tc := range []struct {
		level any
		rule  string
	}{
		{99, "enum.defined_only"},
		{"LOG_LEVEL_UNSPECIFIED", "enum.not_in"},
	} {
		settings := requiredSettings()
		settings["log_level"] = tc.level
		if got := violations(t, settings); !slices.Equal(got, []string{tc.rule}) {
			t.Errorf("log_level %v violated %v, want [%s]", tc.level, got, tc.rule)
		}
	}
}
