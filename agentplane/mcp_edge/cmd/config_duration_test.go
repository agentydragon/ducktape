package main

import (
	"errors"
	"slices"
	"testing"
	"time"

	"buf.build/go/protovalidate"

	"github.com/agentydragon/ducktape/agentplane/mcp_edge/mcpedgeconfig"
	"github.com/agentydragon/ducktape/agentplane/protosettings"
	"github.com/agentydragon/ducktape/agentplane/testing/configtest"
)

// durationBase is a complete settings file but for the duration settings each case supplies.
const durationBase = `actions_target: actions:8080
docs_url: http://docs:8080
actions_token_file: /run/agentplane/action-token/token
rpc_tls:
  listen: 0.0.0.0:8443
  cert_file: /etc/agentplane/tls/tls.crt
  key_file: /etc/agentplane/tls/tls.key
operator_oidc:
  issuer: https://operator.example
  audience: edge
  jwks_uri: https://operator.example/jwks
` + policyServiceSettings

const durationForm = `docs_timeout: "10s"
max_wait: "1.5s"
direct_wait: "0.5s"
identity_claims:
  mode: "off"
  call_timeout: "5s"
  sync_period: "60s"
`

// CLEANUP(added 2026-12-16): Delete the legacy case once config.proto drops the bare-second fields.
const legacyForm = `docs_timeout_seconds: 10
max_wait_seconds: 1.5
direct_wait_seconds: 0.5
identity_claims:
  mode: "off"
  call_timeout_seconds: 5
  sync_period_seconds: 60
`

func TestDurationSettingsResolveTheSameFromEitherForm(t *testing.T) {
	for name, form := range map[string]string{"Duration": durationForm, "legacy seconds": legacyForm} {
		t.Run(name, func(t *testing.T) {
			settingsFile(t, durationBase+form)
			c, err := loadConfig()
			if err != nil {
				t.Fatal(err)
			}
			got := []time.Duration{c.docsTimeout(), c.maxWait(), c.directWait(), c.claimCallTimeout(), c.claimSyncPeriod()}
			want := []time.Duration{10 * time.Second, 1500 * time.Millisecond, 500 * time.Millisecond, 5 * time.Second, time.Minute}
			if !slices.Equal(got, want) {
				t.Fatalf("durations = %v, want %v", got, want)
			}
		})
	}
}

func TestDurationSettingsRejections(t *testing.T) {
	const claims = "identity_claims: {mode: \"off\", call_timeout: 5s, sync_period: 60s}\n"
	for name, tc := range map[string]struct{ document, rule string }{
		"Duration form is valid":   {durationForm, ""},
		"both forms":               {durationForm + "max_wait_seconds: 3\n", "settings.max_wait.one_form"},
		"both nested forms":        {legacyForm + "  call_timeout: 5s\n", "identity_claims.call_timeout.one_form"},
		"required in neither form": {claims, "settings.docs_timeout.required"},
		"zero timeout":             {"docs_timeout: 0s\n" + claims, "duration.gt"},
		"negative wait":            {"docs_timeout: 10s\nmax_wait: -1s\n" + claims, "duration.gte"},
	} {
		t.Run(name, func(t *testing.T) {
			settings := &mcpedgeconfig.Settings{}
			if err := protosettings.Decode(configtest.WriteSettings(t, durationBase+tc.document), settings); err != nil {
				t.Fatal(err)
			}
			var rules []string
			var invalid *protovalidate.ValidationError
			if err := protovalidate.Validate(settings); errors.As(err, &invalid) {
				for _, violation := range invalid.Violations {
					rules = append(rules, violation.Proto.GetRuleId())
				}
			} else if err != nil {
				t.Fatal(err)
			}
			if want := slices.DeleteFunc([]string{tc.rule}, func(rule string) bool { return rule == "" }); !slices.Equal(rules, want) {
				t.Fatalf("violated rules = %v, want %v", rules, want)
			}
		})
	}
}
