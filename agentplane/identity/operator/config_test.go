package operator_test

import (
	"slices"
	"testing"

	"buf.build/go/protovalidate"
	"github.com/agentydragon/ducktape/agentplane/identity/operator"
	"github.com/agentydragon/ducktape/agentplane/identity/operator/operatorconfig"
	"github.com/agentydragon/ducktape/agentplane/protosettings/settingstest"
	"google.golang.org/protobuf/proto"
)

func oidc() *operatorconfig.OperatorOidc {
	return &operatorconfig.OperatorOidc{
		Issuer: proto.String("https://issuer.test/"), Audience: proto.String("test-audience"),
		JwksUri: proto.String("https://issuer.test/jwks/"),
	}
}

// CLEANUP(added 2026-12-17): drop the token_profile column once the field is reserved.
func TestProfileReadsEitherForm(t *testing.T) {
	for _, tc := range []struct {
		profile operatorconfig.TokenProfile
		legacy  string
		want    operator.TokenProfile
	}{
		{operatorconfig.TokenProfile_TOKEN_PROFILE_AUTHENTIK, "authentik", operator.ProfileAuthentik},
		{operatorconfig.TokenProfile_TOKEN_PROFILE_DEX, "dex", operator.ProfileDex},
	} {
		current, legacy := oidc(), oidc()
		current.Profile, legacy.TokenProfile = tc.profile.Enum(), proto.String(tc.legacy)
		for _, settings := range []*operatorconfig.OperatorOidc{current, legacy} {
			if err := protovalidate.Validate(settings); err != nil {
				t.Fatal(err)
			}
			if got := operator.SettingsFromConfig(settings).TokenProfile; got != tc.want {
				t.Errorf("profile %v / token_profile %q read as %q, want %q", settings.Profile, settings.GetTokenProfile(), got, tc.want)
			}
		}
	}
	if got := operator.SettingsFromConfig(oidc()).TokenProfile; got != operator.ProfileAuthentik {
		t.Errorf("absent profile read as %q, want authentik", got)
	}
}

func TestProfileRefusesBothFormsAndUndefinedValues(t *testing.T) {
	for _, tc := range []struct {
		profile operatorconfig.TokenProfile
		legacy  *string
		rule    string
	}{
		{operatorconfig.TokenProfile_TOKEN_PROFILE_DEX, proto.String("dex"), "message.oneof"},
		{99, nil, "enum.defined_only"},
		{operatorconfig.TokenProfile_TOKEN_PROFILE_UNSPECIFIED, nil, "enum.not_in"},
	} {
		settings := oidc()
		settings.Profile, settings.TokenProfile = tc.profile.Enum(), tc.legacy
		if got := settingstest.RuleIDs(t, protovalidate.Validate(settings)); !slices.Equal(got, []string{tc.rule}) {
			t.Errorf("profile %v with token_profile %v: violated rules %v, want [%s]", tc.profile, tc.legacy, got, tc.rule)
		}
	}
}
