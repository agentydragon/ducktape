package operator_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/identity/operator"
	"github.com/agentydragon/ducktape/agentplane/identity/operator/testissuer"
	"github.com/go-jose/go-jose/v4"
)

func TestAnOperatorTokenIsAcceptedOnlyAsItsIssuerSignedItForTheService(t *testing.T) {
	i := testissuer.New(t)
	now := time.Now()
	for _, tc := range []struct {
		name     string
		profile  operator.TokenProfile
		token    string
		accepted bool
	}{
		{"as signed", operator.ProfileAuthentik, i.Token(t, nil), true},
		{"expired within the clock skew", operator.ProfileAuthentik, i.Token(t, map[string]any{"exp": now.Add(-10 * time.Second).Unix()}), true},
		{"expired beyond the clock skew", operator.ProfileAuthentik, i.Token(t, map[string]any{"exp": now.Add(-time.Minute).Unix()}), false},
		{"for another audience", operator.ProfileAuthentik, i.Token(t, map[string]any{"aud": "test-other-audience", "azp": "test-other-audience"}), false},
		{"for two audiences", operator.ProfileAuthentik, i.Token(t, map[string]any{"aud": []string{testissuer.Audience, "test-other-audience"}}), false},
		{"authorized for another party", operator.ProfileAuthentik, i.Token(t, map[string]any{"azp": "test-other-party"}), false},
		{"without an authorized party", operator.ProfileAuthentik, i.Token(t, map[string]any{"azp": nil}), false},
		{"without an authorized party from Dex", operator.ProfileDex, i.Token(t, map[string]any{"azp": nil}), true},
		{"authorized for another party from Dex", operator.ProfileDex, i.Token(t, map[string]any{"azp": "test-other-party"}), false},
		{"without a subject", operator.ProfileAuthentik, i.Token(t, map[string]any{"sub": nil}), false},
		{"with a blank subject", operator.ProfileAuthentik, i.Token(t, map[string]any{"sub": " "}), false},
		{"from another issuer", operator.ProfileAuthentik, i.Token(t, map[string]any{"iss": "https://test-other-issuer.example/"}), false},
		{
			"signed by a key the issuer does not publish", operator.ProfileAuthentik,
			testissuer.Sign(t, jose.SigningKey{Algorithm: jose.RS256, Key: testissuer.NewKey(t)}, testissuer.KeyID, i.Claims(nil)), false,
		},
		{
			"under a key ID the issuer does not publish", operator.ProfileAuthentik,
			testissuer.Sign(t, jose.SigningKey{Algorithm: jose.RS256, Key: i.Key}, "test-unknown-key", i.Claims(nil)), false,
		},
		{
			"signed with a shared secret", operator.ProfileAuthentik,
			testissuer.Sign(t, jose.SigningKey{Algorithm: jose.HS256, Key: []byte("test-shared-secret-of-32-bytes!!")}, testissuer.KeyID, i.Claims(nil)), false,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			verifier, err := operator.NewVerifier(i.Settings(tc.profile))
			if err != nil {
				t.Fatal(err)
			}
			got, err := verifier.Verify(t.Context(), tc.token)
			switch {
			case tc.accepted && (err != nil || got != (operator.Subject{Issuer: i.URL, Subject: testissuer.Subject})):
				t.Errorf("refused: %v, %+v", err, got)
			case !tc.accepted && err == nil:
				t.Errorf("accepted as %+v", got)
			}
		})
	}
}

func TestSlowSigningKeysFailClosed(t *testing.T) {
	i := testissuer.New(t)
	token := i.Token(t, nil)
	for _, stop := range []string{"timeout", "cancel"} {
		t.Run(stop, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			release := make(chan struct{})
			server := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
				if stop == "cancel" {
					cancel()
				}
				select {
				case <-release:
				case <-r.Context().Done():
				}
			}))
			defer server.Close()
			defer close(release)
			settings := i.Settings(operator.ProfileAuthentik)
			settings.JWKSURI = server.URL
			if stop == "timeout" {
				settings.JWKSTimeout = 250 * time.Millisecond
			}
			v, err := operator.NewVerifier(settings)
			if err != nil {
				t.Fatal(err)
			}
			subject, err := v.Verify(ctx, token)
			if err == nil || subject != (operator.Subject{}) || ctx.Err() == context.DeadlineExceeded {
				t.Fatalf("verify: %+v, %v; caller: %v", subject, err, ctx.Err())
			}
			if stop == "cancel" && ctx.Err() != context.Canceled {
				t.Fatalf("verification returned before cancellation: %v", err)
			}
		})
	}
}

func TestMatchesUnverifiedIssuerOnlySelectsTheVerifier(t *testing.T) {
	i := testissuer.New(t)
	verifier, err := operator.NewVerifier(i.Settings(operator.ProfileAuthentik))
	if err != nil {
		t.Fatal(err)
	}
	if !verifier.MatchesUnverifiedIssuer(i.Token(t, nil)) {
		t.Fatal("issuer token did not select its verifier")
	}
	if verifier.MatchesUnverifiedIssuer("not-a-jwt") {
		t.Fatal("malformed token selected the verifier")
	}
}
