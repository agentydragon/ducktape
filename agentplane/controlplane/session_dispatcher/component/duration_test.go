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

func TestDurationSettingsResolve(t *testing.T) {
	for name, test := range map[string]struct {
		file string
		want durations
	}{
		"claims disabled": {requiredFile, durations{
			watchLease:         300 * time.Second,
			mailboxNoticeQuiet: 2 * time.Second, mailboxNoticeMaxWait: 10 * time.Second,
			mailboxNoticeBatchableQuiet: 15 * time.Second, mailboxNoticeBatchableMaxWait: 30 * time.Second,
			harnessHostRequestTimeout: 10 * time.Second,
		}},
		"claims enabled": {
			strings.Replace(withDuration(t, "harness_host_request_timeout: 7s\n"), "identity_claims: disabled\n", claimsEnabledFile, 1) +
				"identity_claim_sync_interval: 60s\nidentity_claim_timeout: 5s\n",
			durations{
				identityClaimSyncInterval: time.Minute, identityClaimTimeout: 5 * time.Second, watchLease: 300 * time.Second,
				mailboxNoticeQuiet: 2 * time.Second, mailboxNoticeMaxWait: 10 * time.Second,
				mailboxNoticeBatchableQuiet: 15 * time.Second, mailboxNoticeBatchableMaxWait: 30 * time.Second,
				harnessHostRequestTimeout: 7 * time.Second,
			},
		},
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
		"sub-second HarnessHost timeout": {withDuration(t, "harness_host_request_timeout: 0.5s\n"), "duration.gte"},
		"no notice wait":                 {withDuration(t, "mailbox_notice_max_wait: 0s\n"), "duration.gt_lte"},
		"no watch lease":                 {withDuration(t, "watch_lease:"), "required"},
		"no notice quiet period":         {withDuration(t, "mailbox_notice_quiet:"), "required"},
		"no notice max wait":             {withDuration(t, "mailbox_notice_max_wait:"), "required"},
		"no HarnessHost timeout":         {withDuration(t, "harness_host_request_timeout:"), "required"},
		"no watch write timeout":         {withDuration(t, "watch_write_timeout:"), "required"},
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
