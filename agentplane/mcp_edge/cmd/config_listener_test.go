package main

import (
	"slices"
	"strings"
	"testing"

	"buf.build/go/protovalidate"

	"github.com/agentydragon/ducktape/agentplane/mcp_edge/mcpedgeconfig"
	"github.com/agentydragon/ducktape/agentplane/protosettings"
	"github.com/agentydragon/ducktape/agentplane/protosettings/settingstest"
	"github.com/agentydragon/ducktape/agentplane/testing/configtest"
)

func TestRPCListenerRefusesMissingOrIncompleteSettings(t *testing.T) {
	for name, tc := range map[string]struct {
		block string
		rules []string
	}{
		"no listener":        {"", []string{"required"}},
		"rpc without spiffe": {strings.Replace(rpcListener, "  spiffe: {ca_file: /etc/agentplane/tls/client-ca.crt}\n", "", 1), []string{"required"}},
		"rpc without tls":    {strings.Replace(rpcListener, "  tls: {cert_file: /etc/agentplane/tls/tls.crt, key_file: /etc/agentplane/tls/tls.key}\n", "", 1), []string{"required"}},
	} {
		t.Run(name, func(t *testing.T) {
			settings := &mcpedgeconfig.Settings{}
			if err := protosettings.Decode(configtest.WriteSettings(t, strings.Replace(testSettings, rpcListener, tc.block, 1)), settings); err != nil {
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
