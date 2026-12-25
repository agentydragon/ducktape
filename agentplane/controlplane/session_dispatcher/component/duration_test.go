package component

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"buf.build/go/protovalidate"

	"github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/dispatcherconfig"
	"github.com/agentydragon/ducktape/agentplane/protosettings"
)

const claimsEnabledFile = "identity_claims: enabled\n"

func withClaimsEnabled(extra string) string {
	return strings.Replace(requiredFile, "identity_claims: disabled\n", claimsEnabledFile, 1) + extra
}

func TestDurationSettingsResolveOrTakeTheirDefaults(t *testing.T) {
	want := durations{
		identityClaimSyncInterval: time.Minute, identityClaimTimeout: 5 * time.Second, dispatcherWatchLease: 30 * time.Second,
		mailboxNoticeQuiet: 1500 * time.Millisecond, mailboxNoticeMaxWait: 10 * time.Second, runnerRequestTimeout: 7 * time.Second,
	}
	for name, test := range map[string]struct {
		file string
		want durations
	}{
		"defaults": {requiredFile, durations{
			dispatcherWatchLease: 300 * time.Second, mailboxNoticeQuiet: 2 * time.Second,
			mailboxNoticeMaxWait: 10 * time.Second, runnerRequestTimeout: 10 * time.Second,
		}},
		"Duration": {withClaimsEnabled("identity_claim_sync_interval: 60s\nidentity_claim_timeout: 5s\n" +
			"dispatcher_watch_lease: 30s\nmailbox_notice_quiet: 1.5s\nmailbox_notice_max_wait: 10s\nrunner_request_timeout: 7s\n"), want},
	} {
		t.Run(name, func(t *testing.T) {
			c, err := loadTestConfig(t, test.file)
			if err != nil {
				t.Fatal(err)
			}
			if got := c.durations(); got != test.want {
				t.Errorf("durations = %+v, want %+v", got, test.want)
			}
		})
	}
}

func TestDurationSettingsRejectOutOfRangeValues(t *testing.T) {
	for name, test := range map[string]struct{ file, rule string }{
		"sub-second runner timeout": {requiredFile + "runner_request_timeout: 0.5s\n", "duration.gte"},
		"no notice wait":            {requiredFile + "mailbox_notice_max_wait: 0s\n", "duration.gt_lte"},
		"claim timeout past interval": {
			withClaimsEnabled("identity_claim_sync_interval: 10s\nidentity_claim_timeout: 60s\n"),
			"settings.identity_claims_enabled",
		},
	} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "settings.yaml")
			if err := os.WriteFile(path, []byte(test.file), 0o600); err != nil {
				t.Fatal(err)
			}
			settings := &dispatcherconfig.Settings{}
			if err := protosettings.Decode(path, settings); err != nil {
				t.Fatal(err)
			}
			var invalid *protovalidate.ValidationError
			if err := protosettings.Validate(settings); !errors.As(err, &invalid) {
				t.Fatalf("validate = %v, want a ValidationError", err)
			}
			var rules []string
			for _, violation := range invalid.Violations {
				rules = append(rules, violation.Proto.GetRuleId())
			}
			if !slices.Contains(rules, test.rule) {
				t.Errorf("violated rules = %v, want %q", rules, test.rule)
			}
		})
	}
}
