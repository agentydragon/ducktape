package settings

import (
	"log/slog"
	"slices"
	"testing"
)

// CLEANUP(added 2026-12-17): drop the log_levels forms once the field is reserved.
func TestLogLevelReadsEitherFormButNotBoth(t *testing.T) {
	for _, tc := range []struct {
		legacy, current string
		want            slog.Level
	}{
		{"DEBUG", "LOG_LEVEL_DEBUG", slog.LevelDebug},
		{"INFO", "LOG_LEVEL_INFO", slog.LevelInfo},
		{"WARNING", "LOG_LEVEL_WARNING", slog.LevelWarn},
		{"ERROR", "LOG_LEVEL_ERROR", slog.LevelError},
	} {
		for _, set := range []func(map[string]any){
			func(s map[string]any) { s["log_levels"] = map[string]string{"root": tc.legacy} },
			func(s map[string]any) { s["log_level"] = tc.current },
		} {
			settings := requiredSettings()
			set(settings)
			writeSettings(t, settings)
			c, err := Load()
			if err != nil {
				t.Fatal(err)
			}
			if got := c.LogLevel(); got != tc.want {
				t.Errorf("%v read as %v, want %v", settings, got, tc.want)
			}
		}
	}
	writeSettings(t, requiredSettings())
	if c, err := Load(); err != nil || c.LogLevel() != slog.LevelInfo {
		t.Errorf("absent log level read as %v, %v; want INFO", c.LogLevel(), err)
	}
	for _, tc := range []struct {
		set  func(map[string]any)
		rule string
	}{
		{func(s map[string]any) {
			s["log_levels"], s["log_level"] = map[string]string{"root": "DEBUG"}, "LOG_LEVEL_DEBUG"
		}, "message.oneof"},
		{func(s map[string]any) { s["log_level"] = 99 }, "enum.defined_only"},
		{func(s map[string]any) { s["log_level"] = "LOG_LEVEL_UNSPECIFIED" }, "enum.not_in"},
	} {
		settings := requiredSettings()
		tc.set(settings)
		if got := violations(t, settings); !slices.Equal(got, []string{tc.rule}) {
			t.Errorf("%v violated %v, want [%s]", settings, got, tc.rule)
		}
	}
}
