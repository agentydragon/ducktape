package main

import (
	"slices"
	"testing"

	"github.com/agentydragon/ducktape/agentplane/protosettings/settingstest"
)

func TestRPCListenerRules(t *testing.T) {
	for name, tc := range map[string]struct {
		change func(map[string]any)
		rules  []string
	}{
		"rpc without spiffe": {func(s map[string]any) {
			delete(s["rpc"].(map[string]any), "spiffe")
		}, []string{"required"}},
		"rpc on the metrics address": {func(s map[string]any) {
			s["metrics_bind_address"] = ":8083"
		}, []string{"settings.distinct_listeners"}},
	} {
		t.Run(name, func(t *testing.T) {
			settings := requiredSettings()
			tc.change(settings)
			writeSettings(t, settings)
			_, err := loadConfig()
			rules := settingstest.RuleIDs(t, err)
			slices.Sort(rules)
			if !slices.Equal(rules, tc.rules) {
				t.Fatalf("violated rules = %v, want %v", rules, tc.rules)
			}
		})
	}
}
