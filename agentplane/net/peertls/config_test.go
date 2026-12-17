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

// CLEANUP(added 2026-12-17): drop the legacy column once Security.mode and tls are reserved.
func TestSecurityReadsEitherFormAlike(t *testing.T) {
	files := &peertls.Config{CertFile: "/run/test/tls.crt", KeyFile: "/run/test/tls.key", CAFile: "/run/test/ca.crt"}
	for _, tc := range []struct {
		name            string
		legacy, current *peertlsconfig.Security
		want            peertls.Security
	}{
		{
			name:    "mutual TLS",
			legacy:  &peertlsconfig.Security{Mode: new("mtls"), Tls: testFiles()},
			current: mtls(testFiles()),
			want:    peertls.Security{Mode: peertls.MutualTLS, TLS: files},
		},
		{
			name:    "insecure",
			legacy:  &peertlsconfig.Security{Mode: new("insecure")},
			current: &peertlsconfig.Security{Transport: &peertlsconfig.Security_Insecure_{Insecure: &peertlsconfig.Security_Insecure{}}},
			want:    peertls.Security{Mode: peertls.Insecure},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for form, settings := range map[string]*peertlsconfig.Security{"legacy": tc.legacy, "current": tc.current} {
				if err := protovalidate.Validate(settings); err != nil {
					t.Fatalf("%s form invalid: %v", form, err)
				}
				if got := peertls.SecurityFromConfig(settings); !reflect.DeepEqual(got, tc.want) {
					t.Errorf("%s form read as %+v, want %+v", form, got, tc.want)
				}
			}
		})
	}
}

func TestSecurityRefusesMixedOrMissingForms(t *testing.T) {
	for name, tc := range map[string]struct {
		settings *peertlsconfig.Security
		rules    []string
	}{
		"neither form": {&peertlsconfig.Security{}, []string{"security.one_form"}},
		"mode beside mtls": {
			&peertlsconfig.Security{Mode: new("mtls"), Tls: testFiles(), Transport: &peertlsconfig.Security_Mtls{Mtls: testFiles()}},
			[]string{"security.one_form"},
		},
		"tls beside mtls": {
			&peertlsconfig.Security{Tls: testFiles(), Transport: &peertlsconfig.Security_Mtls{Mtls: testFiles()}},
			[]string{"security.tls"},
		},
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
