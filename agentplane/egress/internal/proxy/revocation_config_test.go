package proxy

import (
	"os"
	"strings"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/egress/internal/proxy/revocationtestsettings"
	"github.com/agentydragon/ducktape/agentplane/protosettings"
	"github.com/agentydragon/ducktape/agentplane/testing/configtest"
	"github.com/bazelbuild/rules_go/go/runfiles"
)

const revocationTestConfigEnv = "AGENTPLANE_EGRESS_REVOCATION_TEST_CONFIG_FILE"

var revocationTestConfigRlocation string

type revocationTestSettings struct {
	SetupTimeout      time.Duration
	PolicyChangeBound time.Duration
	KnownExpiryBound  time.Duration
	BindingLifetime   time.Duration
}

func loadRevocationTestSettings() (revocationTestSettings, error) {
	path, overridden := os.LookupEnv(revocationTestConfigEnv)
	if !overridden {
		var err error
		path, err = runfiles.Rlocation(revocationTestConfigRlocation)
		if err != nil {
			return revocationTestSettings{}, err
		}
	}
	settings := &revocationtestsettings.RevocationTestSettings{}
	if err := protosettings.Load(path, settings); err != nil {
		return revocationTestSettings{}, err
	}
	return revocationTestSettings{
		SetupTimeout:      settings.GetSetupTimeout().AsDuration(),
		PolicyChangeBound: settings.GetPolicyChangeBound().AsDuration(),
		KnownExpiryBound:  settings.GetKnownExpiryBound().AsDuration(),
		BindingLifetime:   settings.GetBindingLifetime().AsDuration(),
	}, nil
}

func revocationSettings(t *testing.T) revocationTestSettings {
	t.Helper()
	settings, err := loadRevocationTestSettings()
	if err != nil {
		t.Fatal(err)
	}
	return settings
}

func TestRevocationTimingsCanBeOverriddenByFile(t *testing.T) {
	const overridden = "setup_timeout: 7s\npolicy_change_bound: 3s\nknown_expiry_bound: 750ms\nbinding_lifetime: 250ms\n"
	t.Setenv(revocationTestConfigEnv, configtest.WriteSettings(t, overridden))
	want := revocationTestSettings{7 * time.Second, 3 * time.Second, 750 * time.Millisecond, 250 * time.Millisecond}
	if got := revocationSettings(t); got != want {
		t.Fatalf("revocation timings = %+v, want %+v", got, want)
	}

	for name, contents := range map[string]string{
		"missing bound":   strings.ReplaceAll(overridden, "known_expiry_bound: 750ms\n", ""),
		"zero bound":      strings.ReplaceAll(overridden, "750ms", "0s"),
		"second document": overridden + "---\nsetup_timeout: 1s\n",
	} {
		t.Run(name, func(t *testing.T) {
			t.Setenv(revocationTestConfigEnv, configtest.WriteSettings(t, contents))
			if _, err := loadRevocationTestSettings(); err == nil {
				t.Fatal("accepted invalid revocation test settings")
			}
		})
	}
}
