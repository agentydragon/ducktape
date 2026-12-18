package main

import (
	"slices"
	"testing"

	"github.com/agentydragon/ducktape/agentplane/identity/auth/listener"
	"github.com/agentydragon/ducktape/agentplane/protosettings/settingstest"
)

// CLEANUP(added 2026-12-18): drop with grpc_tls; move the rpc-without-spiffe and metrics-address cases to config_test.go.

// useLegacyGRPCTLS replaces rpc with the deprecated grpc_tls form, naming a client CA or not.
func useLegacyGRPCTLS(settings map[string]any, clientCA bool) {
	delete(settings, "rpc")
	legacy := map[string]any{"listen": ":8083", "cert_file": "/run/server/tls.crt", "key_file": "/run/server/tls.key"}
	if clientCA {
		legacy["client_ca_file"] = "/run/client-ca/ca.crt"
	}
	settings["grpc_tls"] = legacy
}

func TestRPCListenerReadsEitherForm(t *testing.T) {
	for name, change := range map[string]func(map[string]any){
		"rpc":      func(map[string]any) {},
		"grpc_tls": func(s map[string]any) { useLegacyGRPCTLS(s, true) },
	} {
		t.Run(name, func(t *testing.T) {
			settings := requiredSettings()
			change(settings)
			writeSettings(t, settings)
			c, err := loadConfig()
			if err != nil {
				t.Fatal(err)
			}
			if got := listener.ListenAddressOrLegacy(c.settings.GetRpc(), c.settings.GetGrpcTls()); got != ":8083" {
				t.Fatalf("listen address = %q", got)
			}
		})
	}
}

func TestRPCListenerRefusesMixedMissingOrIncompleteForms(t *testing.T) {
	for name, tc := range map[string]struct {
		change func(map[string]any)
		rules  []string
	}{
		"both forms": {func(s map[string]any) {
			useLegacyGRPCTLS(s, true)
			s["rpc"] = rpcListener()
		}, []string{"settings.rpc_one_form"}},
		"neither form": {func(s map[string]any) { delete(s, "rpc") }, []string{"settings.rpc_one_form"}},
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
