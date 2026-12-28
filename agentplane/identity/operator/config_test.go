package operator_test

import (
	"slices"
	"testing"
	"time"

	"buf.build/go/protovalidate"
	"github.com/agentydragon/ducktape/agentplane/identity/operator"
	"github.com/agentydragon/ducktape/agentplane/identity/operator/operatorconfig"
	"github.com/agentydragon/ducktape/agentplane/protosettings/settingstest"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/durationpb"
)

func oidc() *operatorconfig.OperatorOidc {
	return &operatorconfig.OperatorOidc{
		Issuer: proto.String("https://issuer.test/"), Audience: proto.String("test-audience"),
		JwksUri: proto.String("https://issuer.test/jwks/"),
	}
}

func TestJWKSTimeout(t *testing.T) {
	settings := oidc()
	if got := operator.SettingsFromConfig(settings).JWKSTimeout; got != 10*time.Second {
		t.Fatalf("absent timeout: %v", got)
	}
	for _, d := range []time.Duration{0, -time.Second, 250 * time.Millisecond} {
		settings.JwksTimeout = durationpb.New(d)
		if err := protovalidate.Validate(settings); (err == nil) != (d > 0) {
			t.Errorf("timeout %v: %v", d, err)
		}
		if got := operator.SettingsFromConfig(settings).JWKSTimeout; got != d {
			t.Errorf("timeout %v read as %v", d, got)
		}
	}
}

func TestProfileReadsTheEnum(t *testing.T) {
	for profile, want := range map[operatorconfig.TokenProfile]operator.TokenProfile{
		operatorconfig.TokenProfile_TOKEN_PROFILE_AUTHENTIK: operator.ProfileAuthentik,
		operatorconfig.TokenProfile_TOKEN_PROFILE_DEX:       operator.ProfileDex,
	} {
		settings := oidc()
		settings.Profile = profile.Enum()
		if err := protovalidate.Validate(settings); err != nil {
			t.Fatal(err)
		}
		if got := operator.SettingsFromConfig(settings).TokenProfile; got != want {
			t.Errorf("profile %v read as %q, want %q", profile, got, want)
		}
	}
	if got := operator.SettingsFromConfig(oidc()).TokenProfile; got != operator.ProfileAuthentik {
		t.Errorf("absent profile read as %q, want authentik", got)
	}
}

func TestProfileRefusesUndefinedValues(t *testing.T) {
	for _, tc := range []struct {
		profile operatorconfig.TokenProfile
		rule    string
	}{
		{99, "enum.defined_only"},
		{operatorconfig.TokenProfile_TOKEN_PROFILE_UNSPECIFIED, "enum.not_in"},
	} {
		settings := oidc()
		settings.Profile = tc.profile.Enum()
		if got := settingstest.RuleIDs(t, protovalidate.Validate(settings)); !slices.Equal(got, []string{tc.rule}) {
			t.Errorf("profile %v: violated rules %v, want [%s]", tc.profile, got, tc.rule)
		}
	}
}
