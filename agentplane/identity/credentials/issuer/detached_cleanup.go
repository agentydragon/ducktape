package issuer

import (
	"context"
	"errors"

	workloadapi "github.com/agentydragon/ducktape/agentplane/identity/credentials/api/v1alpha1"
	"github.com/agentydragon/ducktape/agentplane/identity/credentials/workloadid"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/selection"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// SweepDetachedCertificates uses the active registration source to collect Certificates after
// explicit ownership transfer. Secrets are collected by sweep only after their Certificates go.
func (r *Reconciler) SweepDetachedCertificates(ctx context.Context, namespace string) error {
	if !r.AllowDetachedCertificates || r.Registrations == nil || namespace == "" {
		return errors.New("detached Certificate cleanup requires an explicit registration source and namespace")
	}
	issued, err := labels.NewRequirement(RecordUIDLabel, selection.Exists, nil)
	if err != nil {
		return err
	}
	certificates := &unstructured.UnstructuredList{}
	certificates.SetGroupVersionKind(certificateListGVK)
	if err := r.APIReader.List(ctx, certificates, client.InNamespace(namespace), client.MatchingLabelsSelector{Selector: labels.NewSelector().Add(*issued)}); err != nil {
		return err
	}
	for i := range certificates.Items {
		certificate := &certificates.Items[i]
		if len(certificate.GetOwnerReferences()) != 0 || !certificate.GetDeletionTimestamp().IsZero() {
			continue
		}
		uris, _, err := unstructured.NestedStringSlice(certificate.Object, "spec", "uris")
		if err != nil || len(uris) != 1 {
			continue
		}
		id, err := workloadid.Parse(uris[0])
		if err != nil || id.Namespace != namespace {
			continue
		}
		uid := types.UID(certificate.GetAnnotations()[RegistrationOwnerAnnotation])
		candidate := &workloadapi.WorkloadCredential{
			ObjectMeta: metav1.ObjectMeta{Name: id.Name, Namespace: id.Namespace, UID: uid},
		}
		if !r.ownsCertificate(certificate, candidate) {
			continue
		}
		// Read after seeing the artifact. A stale list cannot make us delete a new
		// incarnation's Certificate, and an unavailable authority cannot look absent.
		record, err := r.Registrations.Get(ctx, types.NamespacedName{Namespace: namespace, Name: id.Name})
		if err != nil && !apierrors.IsNotFound(err) {
			return err
		}
		if err == nil && record.UID == uid {
			continue
		}
		certUID, resourceVersion := certificate.GetUID(), certificate.GetResourceVersion()
		if err := r.Client.Delete(ctx, certificate, client.Preconditions{UID: &certUID, ResourceVersion: &resourceVersion}); err != nil &&
			!apierrors.IsNotFound(err) && !apierrors.IsConflict(err) {
			return err
		}
	}
	_, err = r.sweep(ctx, namespace)
	return err
}
