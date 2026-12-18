package peertls_test

import (
	"reflect"
	"slices"
	"testing"

	"buf.build/go/protovalidate"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	"github.com/agentydragon/ducktape/agentplane/net/peertls/peertlsconfig"
	"github.com/agentydragon/ducktape/agentplane/protosettings/settingstest"
)

func testFiles() *peertlsconfig.TLS {
	return &peertlsconfig.TLS{
		CertFile: new("/run/test/tls.crt"), KeyFile: new("/run/test/tls.key"), CaFile: new("/run/test/ca.crt"),
	}
}

func mtls(files *peertlsconfig.TLS) *peertlsconfig.Security {
	return &peertlsconfig.Security{Transport: &peertlsconfig.Security_Mtls{Mtls: files}}
}

func TestSecurityFromConfig(t *testing.T) {
	for _, tc := range []struct {
		name     string
		settings *peertlsconfig.Security
		want     peertls.Security
	}{
		{
			name:     "mutual TLS",
			settings: mtls(testFiles()),
			want: peertls.Security{Mode: peertls.MutualTLS, TLS: &peertls.Config{
				CertFile: "/run/test/tls.crt", KeyFile: "/run/test/tls.key", CAFile: "/run/test/ca.crt",
			}},
		},
		{
			name:     "insecure",
			settings: &peertlsconfig.Security{Transport: &peertlsconfig.Security_Insecure_{Insecure: &peertlsconfig.Security_Insecure{}}},
			want:     peertls.Security{Mode: peertls.Insecure},
		},
		{name: "absent never reads as insecure", settings: nil, want: peertls.Security{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := peertls.SecurityFromConfig(tc.settings); !reflect.DeepEqual(got, tc.want) {
				t.Errorf("read as %+v, want %+v", got, tc.want)
			}
		})
	}
}

func TestSecurityRefusesMissingOrIncompleteTransport(t *testing.T) {
	for name, tc := range map[string]struct {
		settings *peertlsconfig.Security
		rules    []string
	}{
		"neither transport": {&peertlsconfig.Security{}, []string{"required"}},
		"incomplete mtls files": {
			mtls(&peertlsconfig.TLS{CertFile: new("/run/test/tls.crt")}),
			[]string{"tls.one_source"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			rules := settingstest.RuleIDs(t, protovalidate.Validate(tc.settings))
			slices.Sort(rules)
			if !slices.Equal(rules, tc.rules) {
				t.Errorf("violated rules %v, want %v", rules, tc.rules)
			}
		})
	}
}
