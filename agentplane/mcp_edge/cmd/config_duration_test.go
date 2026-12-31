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
const durationBase = databasePool + `actions_target: actions:8080
docs_url: http://docs:8080
tool_list_timeout: 3s
` + rpcListener + `operator_oidc:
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

const claimsOnly = "identity_claims: {mode: \"off\", call_timeout: 5s, sync_period: 60s}\n"

func TestOAuthTimeouts(t *testing.T) {
	for _, tc := range []struct {
		document           string
		metadata, upstream time.Duration
	}{
		{"", 10 * time.Second, 10 * time.Second},
		{"client_metadata_timeout: 0.25s\nupstream_timeout: 2s\n", 250 * time.Millisecond, 2 * time.Second},
	} {
		settingsFile(t, durationBase+durationForm+tc.document)
		c, err := loadConfig()
		if err != nil {
			t.Fatal(err)
		}
		if c.clientMetadataTimeout() != tc.metadata || c.upstreamTimeout() != tc.upstream {
			t.Errorf("%q: metadata %v, upstream %v", tc.document, c.clientMetadataTimeout(), c.upstreamTimeout())
		}
	}
}

func TestDurationSettingsRead(t *testing.T) {
	for name, tc := range map[string]struct {
		document string
		want     []time.Duration
	}{
		"all set":           {durationForm, []time.Duration{10 * time.Second, 1500 * time.Millisecond, 500 * time.Millisecond, 5 * time.Second, time.Minute}},
		"waits default 30s": {"docs_timeout: 10s\n" + claimsOnly, []time.Duration{10 * time.Second, 30 * time.Second, 30 * time.Second, 5 * time.Second, time.Minute}},
	} {
		t.Run(name, func(t *testing.T) {
			settingsFile(t, durationBase+tc.document)
			c, err := loadConfig()
			if err != nil {
				t.Fatal(err)
			}
			if got := []time.Duration{c.docsTimeout(), c.maxWait(), c.directWait(), c.claimCallTimeout(), c.claimSyncPeriod()}; !slices.Equal(got, tc.want) {
				t.Fatalf("durations = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestDurationSettingsRejections(t *testing.T) {
	for name, tc := range map[string]struct{ document, rule string }{
		"valid":                    {durationForm, ""},
		"zero metadata timeout":    {durationForm + "client_metadata_timeout: 0s\n", "duration.gt"},
		"negative upstream":        {durationForm + "upstream_timeout: -1s\n", "duration.gt"},
		"no docs_timeout":          {claimsOnly, "required"},
		"no call_timeout":          {"docs_timeout: 10s\nidentity_claims: {mode: \"off\", sync_period: 60s}\n", "required"},
		"no sync_period":           {"docs_timeout: 10s\nidentity_claims: {mode: \"off\", call_timeout: 5s}\n", "required"},
		"zero timeout":             {"docs_timeout: 0s\n" + claimsOnly, "duration.gt"},
		"negative wait":            {"docs_timeout: 10s\ndirect_wait: -1s\n" + claimsOnly, "duration.gte"},
		"direct past max":          {"docs_timeout: 10s\nmax_wait: 10s\ndirect_wait: 11s\n" + claimsOnly, "settings.direct_wait_within_max_wait"},
		"default direct past max":  {"docs_timeout: 10s\nmax_wait: 10s\n" + claimsOnly, "settings.direct_wait_within_max_wait"},
		"default max under direct": {"docs_timeout: 10s\ndirect_wait: 31s\n" + claimsOnly, "settings.direct_wait_within_max_wait"},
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
