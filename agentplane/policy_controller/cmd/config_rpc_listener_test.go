package main

import (
	"slices"
	"testing"

	"github.com/agentydragon/ducktape/agentplane/identity/auth/listener"
	"github.com/agentydragon/ducktape/agentplane/protosettings/settingstest"
)

// CLEANUP(added 2026-12-18): drop with grpc_tls; keep the rpc-without-spiffe case until listener.proto requires spiffe.

func rpcListener() map[string]any {
	return map[string]any{
		"listen_address": ":8083",
		"tls":            map[string]any{"cert_file": "/run/server/tls.crt", "key_file": "/run/server/tls.key"},
		"spiffe":         map[string]any{"ca_file": "/run/client-ca/ca.crt"},
	}
}

func TestRPCListenerReadsEitherForm(t *testing.T) {
	for name, change := range map[string]func(map[string]any){
		"rpc":      func(s map[string]any) { delete(s, "grpc_tls"); s["rpc"] = rpcListener() },
		"grpc_tls": func(map[string]any) {},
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
		"both forms":   {func(s map[string]any) { s["rpc"] = rpcListener() }, []string{"settings.rpc_one_form"}},
		"neither form": {func(s map[string]any) { delete(s, "grpc_tls") }, []string{"settings.rpc_one_form"}},
		"rpc without spiffe": {func(s map[string]any) {
			delete(s, "grpc_tls")
			s["rpc"] = rpcListener()
			delete(s["rpc"].(map[string]any), "spiffe")
		}, []string{"listener.auth_one_form", "settings.rpc_spiffe"}},
		"rpc on the metrics address": {func(s map[string]any) {
			delete(s, "grpc_tls")
			s["rpc"] = rpcListener()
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
