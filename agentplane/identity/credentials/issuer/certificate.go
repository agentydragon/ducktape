package issuer

import (
	"time"

	"github.com/agentydragon/ducktape/agentplane/identity/credentials/registration"
	"github.com/agentydragon/ducktape/agentplane/identity/credentials/workloadid"
	"github.com/google/uuid"
	"k8s.io/apimachinery/pkg/api/equality"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
)

const (
	certificateGroup = "cert-manager.io"
	// cert-manager writes it on every Secret it issues.
	certificateNameAnnotation = "cert-manager.io/certificate-name"
	// RegistrationOwnerAnnotation names the registration UID a Certificate was issued for. A
	// registration is no Kubernetes object, so no owner reference collects the Certificate:
	// SweepRevoked does.
	RegistrationOwnerAnnotation = "agentplane.allegedly.works/registration-owner"
)

var (
	certificateGVK     = schema.GroupVersionKind{Group: certificateGroup, Version: "v1", Kind: "Certificate"}
	certificateListGVK = schema.GroupVersionKind{Group: certificateGroup, Version: "v1", Kind: "CertificateList"}
)

// NewCertificate is an empty cert-manager Certificate, for reads and the manager cache.
func NewCertificate() *unstructured.Unstructured {
	certificate := &unstructured.Unstructured{}
	certificate.SetGroupVersionKind(certificateGVK)
	return certificate
}

// certificateObject is the Certificate issuing record's credential id into Secret name. Its labels,
// and through secretTemplate its Secret's, carry the record's UID: cert-manager sets no owner on a
// Secret, so the label is how a superseded generation's Secret is found.
func certificateObject(record registration.Registration, issuer, name, uri, id string) *unstructured.Unstructured {
	labels := func() map[string]interface{} {
		return map[string]interface{}{RecordUIDLabel: record.UID.String(), CredentialIDLabel: id}
	}
	return &unstructured.Unstructured{Object: map[string]interface{}{
		"apiVersion": certificateGVK.GroupVersion().String(),
		"kind":       certificateGVK.Kind,
		"metadata": map[string]interface{}{
			"name":        name,
			"namespace":   record.Namespace,
			"labels":      labels(),
			"annotations": map[string]interface{}{RegistrationOwnerAnnotation: record.UID.String()},
		},
		"spec": map[string]interface{}{
			"secretName":     name,
			"duration":       "24h",
			"renewBefore":    "8h",
			"issuerRef":      map[string]interface{}{"name": issuer, "kind": "ClusterIssuer", "group": certificateGroup},
			"uris":           []interface{}{uri},
			"usages":         []interface{}{"digital signature", "server auth", "client auth"},
			"privateKey":     map[string]interface{}{"algorithm": "ECDSA", "size": int64(256), "rotationPolicy": "Always"},
			"secretTemplate": map[string]interface{}{"labels": labels()},
		},
	}}
}

// certificateSpecMatches compares the identity and key policy the issuer owns. cert-manager's webhook
// may add harmless defaults such as privateKey.encoding and isCA=false; any additional SAN or usage,
// which could give the Secret another workload's identity, is a mismatch.
func certificateSpecMatches(actual, expected map[string]interface{}) bool {
	allowedFields := map[string]struct{}{
		"secretName": {}, "duration": {}, "renewBefore": {}, "issuerRef": {}, "uris": {},
		"usages": {}, "privateKey": {}, "secretTemplate": {}, "isCA": {}, "revisionHistoryLimit": {},
	}
	for field := range actual {
		if _, ok := allowedFields[field]; !ok {
			return false
		}
	}
	for _, field := range []string{"secretName", "issuerRef", "uris", "usages", "secretTemplate"} {
		if !equality.Semantic.DeepEqual(actual[field], expected[field]) {
			return false
		}
	}
	for _, field := range []string{"duration", "renewBefore"} {
		actualDuration, actualOK := actual[field].(string)
		expectedDuration, expectedOK := expected[field].(string)
		actualValue, actualErr := time.ParseDuration(actualDuration)
		expectedValue, expectedErr := time.ParseDuration(expectedDuration)
		if !actualOK || !expectedOK || actualErr != nil || expectedErr != nil || actualValue != expectedValue {
			return false
		}
	}
	if isCA, exists := actual["isCA"]; exists && isCA != false {
		return false
	}
	if revisionLimit, exists := actual["revisionHistoryLimit"]; exists {
		if value, ok := revisionLimit.(int64); !ok || value < 1 {
			return false
		}
	}
	actualKey, ok := actual["privateKey"].(map[string]interface{})
	if !ok {
		return false
	}
	expectedKey := expected["privateKey"].(map[string]interface{})
	for field := range actualKey {
		if field != "algorithm" && field != "size" && field != "rotationPolicy" && field != "encoding" {
			return false
		}
	}
	for _, field := range []string{"algorithm", "size", "rotationPolicy"} {
		if !equality.Semantic.DeepEqual(actualKey[field], expectedKey[field]) {
			return false
		}
	}
	if encoding, exists := actualKey["encoding"]; exists && encoding != "PKCS1" && encoding != "PKCS8" {
		return false
	}
	return true
}

// ownsCertificate accepts a Certificate that still describes this registration. The owner mark
// alone is not enough, even when it has the expected UID.
func (r *Reconciler) ownsCertificate(certificate *unstructured.Unstructured, record registration.Registration) bool {
	uid := record.UID.String()
	if record.UID == uuid.Nil || len(certificate.GetOwnerReferences()) != 0 ||
		certificate.GetNamespace() != record.Namespace || certificate.GetAnnotations()[RegistrationOwnerAnnotation] != uid ||
		certificate.GetLabels()[RecordUIDLabel] != uid {
		return false
	}
	id := certificate.GetLabels()[CredentialIDLabel]
	uri, err := (workloadid.ID{Namespace: record.Namespace, Name: record.Name, CredentialID: id}).URI()
	if err != nil || (certificate.GetName() != "svid-"+record.Name && certificate.GetName() != "svid-"+record.Name+"-"+id) {
		return false
	}
	expected := certificateObject(record, r.Issuer, certificate.GetName(), uri, id)
	actualSpec, _, err := unstructured.NestedMap(certificate.Object, "spec")
	if err != nil {
		return false
	}
	expectedSpec, _, _ := unstructured.NestedMap(expected.Object, "spec")
	return certificateSpecMatches(actualSpec, expectedSpec)
}

// CertificateReady reports whether cert-manager marks the Certificate Ready.
func CertificateReady(certificate *unstructured.Unstructured) bool {
	conditions, _, _ := unstructured.NestedSlice(certificate.Object, "status", "conditions")
	for _, item := range conditions {
		if condition, ok := item.(map[string]interface{}); ok && condition["type"] == "Ready" && condition["status"] == "True" {
			return true
		}
	}
	return false
}
