package configtest

import (
	"fmt"
	"strings"
	"testing"

	"github.com/agentydragon/ducktape/agentplane/net/peertls"
)

const policyTarget = "policy-controller:8443"

// PolicyServiceSettings returns a complete policy_service block for one caller.
func PolicyServiceSettings(clientURI string) string {
	return fmt.Sprintf(`policy_service:
  target: %q
  tls:
    ca_file: /test/ca.crt
    server_uri: %s
    cert_file: /test/client.crt
    key_file: /test/client.key
    client_uri: %s
`, policyTarget, peertls.PolicyControllerURI, clientURI)
}

// CheckPolicyService exercises the service's settings decoder and startup validation.
// load inserts the supplied YAML block and returns the decoded PolicyService target.
func CheckPolicyService(t *testing.T, clientURI, otherClientURI string, load func(*testing.T, string) (string, error)) {
	t.Helper()
	complete := PolicyServiceSettings(clientURI)
	t.Run("complete", func(t *testing.T) {
		target, err := load(t, complete)
		if err != nil || target != policyTarget {
			t.Fatalf("policy_service target = %q, error = %v, want %q", target, err, policyTarget)
		}
	})
	serverOnly, _, _ := strings.Cut(complete, "    cert_file:")
	for name, block := range map[string]string{
		"absent":                  "",
		"missing target":          strings.Replace(complete, fmt.Sprintf("  target: %q\n", policyTarget), "", 1),
		"empty target":            strings.Replace(complete, policyTarget, "", 1),
		"another caller identity": PolicyServiceSettings(otherClientURI),
		"another server":          strings.Replace(complete, peertls.PolicyControllerURI, peertls.ActionsURI, 1),
		"no client SVID":          serverOnly,
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := load(t, block); err == nil {
				t.Fatal("accepted missing or invalid policy_service")
			}
		})
	}
}
