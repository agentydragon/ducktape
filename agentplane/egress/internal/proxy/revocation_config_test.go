package proxy

import (
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/configfile"
	"github.com/agentydragon/ducktape/agentplane/testing/configtest"
	"github.com/bazelbuild/rules_go/go/runfiles"
)

const revocationTestConfigEnv = "AGENTPLANE_EGRESS_REVOCATION_TEST_CONFIG_FILE"

var revocationTestConfigRlocation string

type revocationTestSettings struct {
	SetupTimeout      time.Duration `yaml:"setup_timeout"`
	PolicyChangeBound time.Duration `yaml:"policy_change_bound"`
	KnownExpiryBound  time.Duration `yaml:"known_expiry_bound"`
	BindingLifetime   time.Duration `yaml:"binding_lifetime"`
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
	var settings revocationTestSettings
	if err := configfile.DecodeKnownFieldsFile(path, &settings); err != nil {
		return revocationTestSettings{}, err
	}
	for _, field := range []struct {
		name  string
		value time.Duration
	}{
		{"setup_timeout", settings.SetupTimeout},
		{"policy_change_bound", settings.PolicyChangeBound},
		{"known_expiry_bound", settings.KnownExpiryBound},
		{"binding_lifetime", settings.BindingLifetime},
	} {
		if field.value <= 0 {
			return revocationTestSettings{}, fmt.Errorf("%s is required and must be positive", field.name)
		}
	}
	return settings, nil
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
		"unknown key":     overridden + "policy_partition_cutoff: 30s\n",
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
