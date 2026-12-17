package listener

import (
	"slices"
	"testing"

	"buf.build/go/protovalidate"
	"github.com/agentydragon/ducktape/agentplane/identity/auth/listener/listenerconfig"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	"github.com/agentydragon/ducktape/agentplane/protosettings/settingstest"
)

func testListener() *listenerconfig.Listener {
	return &listenerconfig.Listener{
		ListenAddress: new("127.0.0.1:8443"),
		Tls:           &listenerconfig.TLS{CertFile: new("/test/tls.crt"), KeyFile: new("/test/tls.key")},
	}
}

// CLEANUP(added 2026-12-17): drop the legacy form once Listener.auth is reserved.
func TestSPIFFEAuthReadsEitherForm(t *testing.T) {
	legacy, current := testListener(), testListener()
	legacy.Auth = []*listenerconfig.Auth{{Mode: new(SPIFFE), CaFile: new("/test/ca.crt")}}
	current.Spiffe = &listenerconfig.SpiffeAuth{CaFile: new("/test/ca.crt")}
	want := peertls.Config{CertFile: "/test/tls.crt", KeyFile: "/test/tls.key", CAFile: "/test/ca.crt"}
	for name, settings := range map[string]*listenerconfig.Listener{"auth": legacy, "spiffe": current} {
		if err := protovalidate.Validate(settings); err != nil {
			t.Fatalf("%s form invalid: %v", name, err)
		}
		if got := listenerFiles(settings); got != want {
			t.Errorf("%s form read as %+v, want %+v", name, got, want)
		}
	}
}

func TestSPIFFEAuthRefusesMixedMissingOrIncompleteForms(t *testing.T) {
	for name, tc := range map[string]struct {
		change func(*listenerconfig.Listener)
		rules  []string
	}{
		"neither form": {func(*listenerconfig.Listener) {}, []string{"listener.auth_one_form"}},
		"both forms": {func(l *listenerconfig.Listener) {
			l.Auth = []*listenerconfig.Auth{{Mode: new(SPIFFE), CaFile: new("/test/ca.crt")}}
			l.Spiffe = &listenerconfig.SpiffeAuth{CaFile: new("/test/ca.crt")}
		}, []string{"listener.auth_one_form"}},
		"spiffe without tls": {func(l *listenerconfig.Listener) {
			l.Tls = nil
			l.Spiffe = &listenerconfig.SpiffeAuth{CaFile: new("/test/ca.crt")}
		}, []string{"listener.spiffe_requires_tls"}},
		"spiffe without CA": {func(l *listenerconfig.Listener) {
			l.Spiffe = &listenerconfig.SpiffeAuth{}
		}, []string{"required"}},
		"relative CA": {func(l *listenerconfig.Listener) {
			l.Spiffe = &listenerconfig.SpiffeAuth{CaFile: new("test/ca.crt")}
		}, []string{"string.prefix"}},
	} {
		t.Run(name, func(t *testing.T) {
			settings := testListener()
			tc.change(settings)
			if rules := settingstest.RuleIDs(t, protovalidate.Validate(settings)); !slices.Equal(rules, tc.rules) {
				t.Errorf("violated rules %v, want %v", rules, tc.rules)
			}
		})
	}
}
