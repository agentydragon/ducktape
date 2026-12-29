package auth

import (
	"crypto/ed25519"
	"encoding/base64"
	"os"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/app/appconfig"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/durationpb"
)

func oidcSettings(issuer, publicBaseURL string, keys ...string) *appconfig.Oidc {
	return &appconfig.Oidc{
		Issuer: proto.String(issuer), PublicBaseUrl: proto.String(publicBaseURL), StaticEd25519Keys: keys,
		SessionMax: durationpb.New(time.Hour), SessionIdle: durationpb.New(10 * time.Minute),
		SessionActivityStep: durationpb.New(time.Minute), TokenRenewBefore: durationpb.New(45 * time.Second),
	}
}

func clearOIDCSecretEnv(t *testing.T) {
	t.Helper()
	for _, name := range []string{
		"AGENTPLANE_OIDC_CLIENT_ID",
		"AGENTPLANE_OIDC_CLIENT_SECRET",
		"AGENTPLANE_OIDC_SESSION_SECRET",
	} {
		t.Setenv(name, "")
		if err := os.Unsetenv(name); err != nil {
			t.Fatal(err)
		}
	}
}

func setOIDCSecretEnv(t *testing.T) {
	t.Helper()
	t.Setenv("AGENTPLANE_OIDC_CLIENT_ID", "client")
	t.Setenv("AGENTPLANE_OIDC_CLIENT_SECRET", "client-secret")
	t.Setenv("AGENTPLANE_OIDC_SESSION_SECRET", "session-secret")
}

func TestLoadOIDCRequiresTheStaticSectionForSecretInputs(t *testing.T) {
	clearOIDCSecretEnv(t)
	if config, err := LoadOIDC(nil); err != nil || config != nil {
		t.Fatalf("unconfigured OIDC = (%+v, %v), want (nil, nil)", config, err)
	}
	t.Setenv("AGENTPLANE_OIDC_CLIENT_ID", "client")
	if config, err := LoadOIDC(nil); err == nil || config != nil {
		t.Fatalf("partial Secret overlay = (%+v, %v), want an error", config, err)
	}
}

func TestLoadOIDCRequiresCompleteSecretInputsWhenStaticSettingsExist(t *testing.T) {
	clearOIDCSecretEnv(t)
	settings := oidcSettings("https://auth.example.test/", "https://app.example.test")
	if config, err := LoadOIDC(settings); err == nil || config != nil {
		t.Fatalf("OIDC without Secret inputs = (%+v, %v), want an error", config, err)
	}
}

func TestLoadOIDCPreservesExplicitTokenRenewZero(t *testing.T) {
	clearOIDCSecretEnv(t)
	setOIDCSecretEnv(t)
	settings := oidcSettings("https://auth.example.test/", "https://app.example.test")
	settings.TokenRenewBefore = durationpb.New(0)
	config, err := LoadOIDC(settings)
	if err != nil {
		t.Fatal(err)
	}
	if config.TokenRenewBeforeSeconds != 0 {
		t.Fatalf("explicit token renew zero changed to %d", config.TokenRenewBeforeSeconds)
	}
}

func TestLoadOIDCRefusesAMissingLoginLifetime(t *testing.T) {
	clearOIDCSecretEnv(t)
	setOIDCSecretEnv(t)
	for name, clear := range map[string]func(*appconfig.Oidc){
		"session_max":           func(s *appconfig.Oidc) { s.SessionMax = nil },
		"session_idle":          func(s *appconfig.Oidc) { s.SessionIdle = nil },
		"session_activity_step": func(s *appconfig.Oidc) { s.SessionActivityStep = nil },
	} {
		settings := oidcSettings("https://auth.example.test/", "https://app.example.test")
		clear(settings)
		if config, err := LoadOIDC(settings); err == nil || config != nil {
			t.Errorf("without %s = (%+v, %v), want an error", name, config, err)
		}
	}
}

func TestLoadOIDCRejectsInvalidStaticSettings(t *testing.T) {
	clearOIDCSecretEnv(t)
	setOIDCSecretEnv(t)
	for _, settings := range []*appconfig.Oidc{
		oidcSettings("http://auth.example.test/", "https://app.example.test"),
		oidcSettings("https://auth.example.test/", "https://app.example.test?tenant=x"),
	} {
		if config, err := LoadOIDC(settings); err == nil || config != nil {
			t.Errorf("accepted invalid OIDC settings %+v: config=%+v err=%v", settings, config, err)
		}
	}
}

func TestLoadOIDCPinsKeysOnlyForTestIssuers(t *testing.T) {
	clearOIDCSecretEnv(t)
	setOIDCSecretEnv(t)
	public, _, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	keys := []string{base64.RawURLEncoding.EncodeToString(public)}
	config, err := LoadOIDC(oidcSettings("https://operator-tokens.test", "https://app.example.test", keys...))
	if err != nil || len(config.StaticKeys) != 1 || !config.StaticKeys[0].Equal(public) {
		t.Fatalf("pinned test issuer = (%+v, %v)", config, err)
	}
	for _, settings := range []*appconfig.Oidc{
		// A real issuer's keys come from discovery: production's is refused the same way.
		oidcSettings("https://auth.example.com/application/o/agentplane/", "https://app.example.test", keys...),
		oidcSettings("https://operator-tokens.test.example.com/", "https://app.example.test", keys...),
		oidcSettings("https://operator-tokens.test", "https://app.example.test", "not-a-key"),
	} {
		if config, err := LoadOIDC(settings); err == nil || config != nil {
			t.Errorf("accepted pinned keys %+v: config=%+v err=%v", settings, config, err)
		}
	}
}
