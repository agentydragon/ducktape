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

func TestSPIFFEAuthRead(t *testing.T) {
	settings := testListener()
	settings.Spiffe = &listenerconfig.SpiffeAuth{CaFile: new("/test/ca.crt")}
	if err := protovalidate.Validate(settings); err != nil {
		t.Fatal(err)
	}
	if got, want := listenerFiles(settings), (peertls.Config{CertFile: "/test/tls.crt", KeyFile: "/test/tls.key", CAFile: "/test/ca.crt"}); got != want {
		t.Errorf("read as %+v, want %+v", got, want)
	}
}

func TestSPIFFEAuthRefusesMissingOrIncompleteSettings(t *testing.T) {
	for name, tc := range map[string]struct {
		change func(*listenerconfig.Listener)
		rules  []string
	}{
		"no spiffe": {func(*listenerconfig.Listener) {}, []string{"required"}},
		"no tls": {func(l *listenerconfig.Listener) {
			l.Tls = nil
			l.Spiffe = &listenerconfig.SpiffeAuth{CaFile: new("/test/ca.crt")}
		}, []string{"required"}},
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
