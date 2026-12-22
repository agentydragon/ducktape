package issuer

import (
	"testing"

	"github.com/agentydragon/ducktape/agentplane/identity/credentials/registration"
	"github.com/google/uuid"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
)

// cert-manager's webhook defaults fields of a Certificate the issuer wrote; anything that could give
// its Secret another identity or key policy is a mismatch.
func TestCertificateSpecMatchesCertManagerDefaults(t *testing.T) {
	record := registration.Registration{Namespace: "test-workloads", Name: "test-agent", UID: uuid.MustParse("00000000-0000-4000-8000-0000000000b1")}
	const uri = "spiffe://agentplane/test-workloads/test-agent/0123456789abcdef0123456789abcdef"
	expected, _, err := unstructured.NestedMap(certificateObject(record, "test-workload-issuer", "svid-test", uri, "0123456789abcdef0123456789abcdef").Object, "spec")
	if err != nil {
		t.Fatal(err)
	}
	withDefaults := runtime.DeepCopyJSON(expected)
	withDefaults["duration"] = "24h0m0s"
	withDefaults["renewBefore"] = "8h0m0s"
	withDefaults["isCA"] = false
	withDefaults["revisionHistoryLimit"] = int64(1)
	withDefaults["privateKey"].(map[string]interface{})["encoding"] = "PKCS8"
	if !certificateSpecMatches(withDefaults, expected) {
		t.Fatal("cert-manager defaults or canonical durations rejected an otherwise matching certificate")
	}

	for name, mutate := range map[string]func(map[string]interface{}){
		"URI": func(spec map[string]interface{}) {
			spec["uris"] = []interface{}{"spiffe://agentplane/test-other/test-agent/0123456789abcdef0123456789abcdef"}
		},
		"issuer": func(spec map[string]interface{}) {
			spec["issuerRef"].(map[string]interface{})["name"] = "test-other-issuer"
		},
		"issuer kind": func(spec map[string]interface{}) { spec["issuerRef"].(map[string]interface{})["kind"] = "Issuer" },
		"secret name": func(spec map[string]interface{}) { spec["secretName"] = "test-shared-secret" },
		"extra usage": func(spec map[string]interface{}) {
			spec["usages"] = []interface{}{"digital signature", "server auth", "code signing"}
		},
		"rotation policy": func(spec map[string]interface{}) {
			spec["privateKey"].(map[string]interface{})["rotationPolicy"] = "Never"
		},
		"extra SAN field": func(spec map[string]interface{}) { spec["dnsNames"] = []interface{}{"other.example"} },
		"a CA":            func(spec map[string]interface{}) { spec["isCA"] = true },
		"secret labels":   func(spec map[string]interface{}) { spec["secretTemplate"] = map[string]interface{}{} },
	} {
		t.Run(name, func(t *testing.T) {
			actual := runtime.DeepCopyJSON(expected)
			mutate(actual)
			if certificateSpecMatches(actual, expected) {
				t.Fatal("certificate with a different identity or key policy was accepted")
			}
		})
	}
}

func TestSecretNameSurvivesImportAndDoesNotReuseAnInvalidatedBoxSecret(t *testing.T) {
	const oldID = "0123456789abcdef0123456789abcdef"
	const nextID = "1123456789abcdef0123456789abcdef"
	record := registration.Registration{Name: "box", Holder: registration.ActionBox{Caller: registration.Identity{Name: "test-agent", UID: "test-agent-uid"}}}
	if got := secretName(record, oldID); got != "svid-box" {
		t.Fatalf("initial Secret name = %q", got)
	}
	record.Status.CredentialID, record.Status.SecretName = oldID, "svid-existing-box"
	if got := secretName(record, oldID); got != record.Status.SecretName {
		t.Fatalf("live import selected a different Secret: %q", got)
	}
	record.Status.CredentialID = "" // The store revoked the old URI but retained artifact provenance.
	if got := secretName(record, nextID); got != "svid-box-"+nextID {
		t.Fatalf("rotated box selected an old Secret: %q", got)
	}
}
