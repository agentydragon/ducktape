package main

import (
	"slices"
	"strings"
	"testing"

	"buf.build/go/protovalidate"

	"github.com/agentydragon/ducktape/agentplane/identity/auth/listener"
	"github.com/agentydragon/ducktape/agentplane/mcp_edge/mcpedgeconfig"
	"github.com/agentydragon/ducktape/agentplane/protosettings"
	"github.com/agentydragon/ducktape/agentplane/protosettings/settingstest"
	"github.com/agentydragon/ducktape/agentplane/testing/configtest"
)

// CLEANUP(added 2026-12-18): drop with rpc_tls; keep the rpc-without-spiffe case until listener.proto requires spiffe.

const legacyRPCTLS = `rpc_tls:
  listen: 0.0.0.0:8443
  cert_file: /etc/agentplane/tls/tls.crt
  key_file: /etc/agentplane/tls/tls.key
`

const rpcListener = `rpc:
  listen_address: 0.0.0.0:8443
  tls: {cert_file: /etc/agentplane/tls/tls.crt, key_file: /etc/agentplane/tls/tls.key}
  spiffe: {ca_file: /etc/agentplane/tls/client-ca.crt}
`

func TestRPCListenerReadsEitherForm(t *testing.T) {
	for name, block := range map[string]string{"rpc": rpcListener, "rpc_tls": legacyRPCTLS} {
		t.Run(name, func(t *testing.T) {
			settingsFile(t, strings.Replace(testSettings, legacyRPCTLS, block, 1))
			c, err := loadConfig()
			if err != nil {
				t.Fatal(err)
			}
			if got := listener.ListenAddressOrLegacy(c.settings.GetRpc(), c.settings.GetRpcTls()); got != "0.0.0.0:8443" {
				t.Fatalf("listen address = %q", got)
			}
		})
	}
}

func TestRPCListenerRefusesMixedMissingOrIncompleteForms(t *testing.T) {
	for name, tc := range map[string]struct {
		block string
		rules []string
	}{
		"both forms":         {rpcListener + legacyRPCTLS, []string{"settings.rpc_one_form"}},
		"neither form":       {"", []string{"settings.rpc_one_form"}},
		"rpc without spiffe": {strings.Replace(rpcListener, "  spiffe: {ca_file: /etc/agentplane/tls/client-ca.crt}\n", "", 1), []string{"listener.auth_one_form", "settings.rpc_spiffe"}},
		"rpc without tls":    {strings.Replace(rpcListener, "  tls: {cert_file: /etc/agentplane/tls/tls.crt, key_file: /etc/agentplane/tls/tls.key}\n", "", 1), []string{"listener.spiffe_requires_tls", "settings.rpc_spiffe"}},
	} {
		t.Run(name, func(t *testing.T) {
			settings := &mcpedgeconfig.Settings{}
			if err := protosettings.Decode(configtest.WriteSettings(t, strings.Replace(testSettings, legacyRPCTLS, tc.block, 1)), settings); err != nil {
				t.Fatal(err)
			}
			rules := settingstest.RuleIDs(t, protovalidate.Validate(settings))
			slices.Sort(rules)
			if !slices.Equal(rules, tc.rules) {
				t.Fatalf("violated rules = %v, want %v", rules, tc.rules)
			}
		})
	}
}
