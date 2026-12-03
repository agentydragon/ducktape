package issuer

import (
	"context"
	"errors"
	"fmt"

	workloadapi "github.com/agentydragon/ducktape/agentplane/identity/credentials/api/v1alpha1"
	"github.com/agentydragon/ducktape/agentplane/identity/credentials/workloadid"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// RegistrationOwnerAnnotation identifies a detached Certificate that must be collected by the
// registration provisioner, not by the Kubernetes registration owner's garbage collector.
const RegistrationOwnerAnnotation = "agentplane.allegedly.works/registration-owner"

// HandoffCertificateOwner prepares retirement for one already-issued registration. Its caller
// must have paused the native issuer and started a provisioner that understands detached
// Certificates before calling it. It never writes the Certificate spec, Secret or key.
func HandoffCertificateOwner(ctx context.Context, objects client.Client, record *workloadapi.WorkloadCredential, issuer string) error {
	if record == nil || record.GetUID() == "" || record.GetName() == "" || record.GetNamespace() == "" ||
		issuer == "" || record.Status.SecretName == "" || !record.GetDeletionTimestamp().IsZero() {
		return errors.New("a live issued workload registration and its issuer are required")
	}
	id, err := workloadid.Parse(record.Status.URI)
	if err != nil || id.Namespace != record.Namespace || id.Name != record.Name || id.CredentialID != record.Status.CredentialID {
		return errors.New("workload registration URI does not match its accepted credential")
	}
	current := NewCertificate()
	key := types.NamespacedName{Namespace: record.Namespace, Name: record.Status.SecretName}
	if err := objects.Get(ctx, key, current); err != nil {
		return err
	}
	if !current.GetDeletionTimestamp().IsZero() || !certificateReady(current) ||
		current.GetLabels()[RecordUIDLabel] != string(record.UID) || current.GetLabels()[CredentialIDLabel] != id.CredentialID {
		return fmt.Errorf("Certificate %s is not ready or its registration has changed", key)
	}
	desired := certificateObject(record, issuer, key.Name, record.Status.URI, id.CredentialID)
	currentSpec, _, err := unstructured.NestedMap(current.Object, "spec")
	if err != nil {
		return err
	}
	desiredSpec, _, err := unstructured.NestedMap(desired.Object, "spec")
	if err != nil {
		return err
	}
	if !certificateSpecMatches(currentSpec, desiredSpec) {
		return fmt.Errorf("Certificate %s has a different issuer, URI or Secret", key)
	}
	mark := string(record.UID)
	if len(current.GetOwnerReferences()) == 0 && current.GetAnnotations()[RegistrationOwnerAnnotation] == mark {
		return nil
	}
	ref := metav1.GetControllerOfNoCopy(current)
	if len(current.GetOwnerReferences()) != 1 || ref == nil || ref.UID != record.UID ||
		ref.Name != record.Name || ref.APIVersion != workloadapi.SchemeGroupVersion.String() || ref.Kind != workloadapi.Kind {
		return fmt.Errorf("Certificate %s does not have the expected native registration owner", key)
	}
	previous := current.DeepCopy()
	annotations := current.GetAnnotations()
	if annotations == nil {
		annotations = make(map[string]string)
	}
	annotations[RegistrationOwnerAnnotation] = mark
	current.SetAnnotations(annotations)
	current.SetOwnerReferences(nil)
	return objects.Patch(ctx, current, client.MergeFromWithOptions(previous, client.MergeFromWithOptimisticLock{}))
}

// ownsCertificate accepts a native owner or a detached Certificate that still describes this
// registration. The detached mark alone is not enough, even when it has the expected UID.
func (r *Reconciler) ownsCertificate(certificate *unstructured.Unstructured, record *workloadapi.WorkloadCredential) bool {
	if metav1.IsControlledBy(certificate, record) {
		return true
	}
	uid := string(record.UID)
	if !r.AllowDetachedCertificates || uid == "" || len(certificate.GetOwnerReferences()) != 0 ||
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
