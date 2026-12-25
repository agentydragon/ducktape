package issuer

import (
	"context"
	"errors"

	"github.com/agentydragon/ducktape/agentplane/identity/credentials/registration"
	"github.com/agentydragon/ducktape/agentplane/identity/credentials/workloadid"
	"github.com/google/uuid"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/selection"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// SweepRevoked deletes the Certificates of namespace's revoked registrations, then each such
// Secret whose Certificate is gone.
func (r *Reconciler) SweepRevoked(ctx context.Context, namespace string) error {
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
		if !certificate.GetDeletionTimestamp().IsZero() {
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
		uid, err := uuid.Parse(certificate.GetAnnotations()[RegistrationOwnerAnnotation])
		if err != nil || !r.ownsCertificate(certificate, registration.Registration{Namespace: id.Namespace, Name: id.Name, UID: uid}) {
			continue
		}
		// Read after seeing the artifact. A stale list cannot make us delete a new
		// incarnation's Certificate, and an unavailable authority cannot look absent.
		record, err := r.Registrations.Get(ctx, namespace, id.Name)
		if err != nil && !errors.Is(err, registration.ErrNotFound) {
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
