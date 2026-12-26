// Package issuer is the workload-identity component's reconciler, hosted in the Policy Controller.
// It is the only writer of workload Certificates and of registration status: it mints each
// registration's credential ID and URI, has cert-manager issue them, and reports the result. It
// never reads an owner.
package issuer

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/agentydragon/ducktape/agentplane/identity/credentials/registration"
	"github.com/agentydragon/ducktape/agentplane/identity/credentials/workloadid"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/selection"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

const (
	// RecordUIDLabel names the WorkloadCredential a Certificate and its Secret were issued for.
	RecordUIDLabel = "agentplane.allegedly.works/workload-credential-uid"
	// CredentialIDLabel is the credential ID a Certificate and its Secret carry.
	CredentialIDLabel = "agentplane.allegedly.works/workload-credential-id"

	retry = 5 * time.Second
)

// Registrations is the issuer's view of registration metadata. Certificates and Secrets always
// go through the Kubernetes client.
type Registrations interface {
	Get(ctx context.Context, namespace, name string) (registration.Registration, error)
	List(ctx context.Context, namespace string) ([]registration.Registration, error)
	// Report writes status if record is still the revision it names, and returns
	// registration.ErrChanged otherwise.
	Report(ctx context.Context, record registration.Registration, status registration.Status) error
}

// Reconciler provisions Certificates for PolicyService's registrations. Its caller drives it: a
// Reconcile per registration, and SweepRevoked per namespace.
type Reconciler struct {
	Registrations Registrations
	// Client reads Certificates from the cache and writes through the API server.
	Client client.Client
	// APIReader reads Secrets, which the cache does not hold, and lists by label for cleanup.
	APIReader client.Reader
	// Issuer is the cert-manager ClusterIssuer that signs workload certificates.
	Issuer string
}

func (r *Reconciler) Reconcile(ctx context.Context, request ctrl.Request) (ctrl.Result, error) {
	record, err := r.Registrations.Get(ctx, request.Namespace, request.Name)
	if errors.Is(err, registration.ErrNotFound) {
		return r.sweep(ctx, request.Namespace)
	} else if err != nil {
		return ctrl.Result{}, err
	}
	status := record.Status
	bound := registration.IncarnationOf(record.Binding)
	// A credential ID lives exactly as long as the binding it was accepted for.
	if !validCredentialID(status.CredentialID) || (status.Accepted != nil && status.Accepted != bound) {
		id, err := newCredentialID()
		if err != nil {
			return ctrl.Result{}, err
		}
		status.CredentialID, status.Accepted = id, nil
	}
	// The first binding after a fresh ID accepts it: the incarnation was started with it.
	if status.Accepted == nil {
		status.Accepted = bound
	}
	uri, err := workloadid.ID{Namespace: record.Namespace, Name: record.Name, CredentialID: status.CredentialID}.URI()
	if err != nil {
		return ctrl.Result{}, fmt.Errorf("workload registration %s: %w", request.NamespacedName, err)
	}
	status.SecretName = secretName(record, status.CredentialID)
	status.ObservedGeneration = record.Generation
	// Record a fresh ID before its Certificate exists, so no issued certificate carries an ID the
	// status does not.
	if status.CredentialID != record.Status.CredentialID || status.Accepted != record.Status.Accepted {
		status.Ready = &registration.Condition{Reason: "CertificatePending", Message: "a credential ID was issued"}
		return r.writeStatus(ctx, record, status, ctrl.Result{})
	}

	ready, err := r.ensureCertificate(ctx, record, status, uri)
	if err != nil {
		return ctrl.Result{}, err
	}
	requeue := ctrl.Result{}
	if !ready.True {
		requeue.RequeueAfter = retry
	} else if pending, err := r.deleteSuperseded(ctx, record, status.SecretName); err != nil {
		return ctrl.Result{}, err
	} else if pending {
		requeue.RequeueAfter = retry
	}
	status.Ready = &ready
	return r.writeStatus(ctx, record, status, requeue)
}

func (r *Reconciler) writeStatus(ctx context.Context, record registration.Registration, status registration.Status, result ctrl.Result) (ctrl.Result, error) {
	if sameStatus(record.Status, status) {
		return result, nil
	}
	if err := r.Registrations.Report(ctx, record, status); err != nil {
		if errors.Is(err, registration.ErrChanged) {
			return ctrl.Result{Requeue: true}, nil
		}
		return ctrl.Result{}, err
	}
	return result, nil
}

func sameStatus(a, b registration.Status) bool {
	readyA, readyB := a.Ready, b.Ready
	a.Ready, b.Ready = nil, nil
	return a == b && (readyA == nil) == (readyB == nil) && (readyA == nil || *readyA == *readyB)
}

// The Secret belongs to the credential ID, including while its first Pod binding is accepted.
// An initially unbound record of no Environment's, a standing workload's, gets the stable name its
// Deployment needs; rotating its ID later always selects a fresh name, even when the binding was cleared.
func secretName(record registration.Registration, id string) string {
	if id == record.Status.CredentialID && record.Status.SecretName != "" {
		return record.Status.SecretName
	}
	if _, environment := record.Holder.(registration.Environment); record.Status.CredentialID == "" && record.Status.SecretName == "" && !environment && record.Binding == nil {
		return "svid-" + record.Name
	}
	return "svid-" + record.Name + "-" + id
}

// ensureCertificate has cert-manager issue status's credential, and reports the Ready condition.
func (r *Reconciler) ensureCertificate(ctx context.Context, record registration.Registration, status registration.Status, uri string) (registration.Condition, error) {
	name := status.SecretName
	desired := certificateObject(record, r.Issuer, name, uri, status.CredentialID)
	current := NewCertificate()
	err := r.Client.Get(ctx, types.NamespacedName{Namespace: record.Namespace, Name: name}, current)
	if apierrors.IsNotFound(err) {
		if err := r.Client.Create(ctx, desired); err != nil && !apierrors.IsAlreadyExists(err) {
			return registration.Condition{}, fmt.Errorf("create Certificate %s/%s: %w", record.Namespace, name, err)
		}
		return registration.Condition{Reason: "CertificatePending", Message: fmt.Sprintf("Certificate %s is waiting for cert-manager", name)}, nil
	}
	if err != nil {
		return registration.Condition{}, err
	}
	if !current.GetDeletionTimestamp().IsZero() {
		return registration.Condition{Reason: "CertificatePending", Message: fmt.Sprintf("Certificate %s is being deleted", name)}, nil
	}
	if !r.ownsCertificate(current, record) {
		return registration.Condition{Reason: "CertificateConflict", Message: fmt.Sprintf("Certificate %s is not this record's", name)}, nil
	}
	currentSpec, _, err := unstructured.NestedMap(current.Object, "spec")
	if err != nil {
		return registration.Condition{}, err
	}
	desiredSpec, _, _ := unstructured.NestedMap(desired.Object, "spec")
	if !certificateSpecMatches(currentSpec, desiredSpec) {
		return registration.Condition{Reason: "CertificateIdentityConflict", Message: fmt.Sprintf("Certificate %s does not carry this record's identity", name)}, nil
	}
	if !CertificateReady(current) {
		return registration.Condition{Reason: "CertificatePending", Message: fmt.Sprintf("Certificate %s is not Ready", name)}, nil
	}
	var secret corev1.Secret
	if err := r.APIReader.Get(ctx, types.NamespacedName{Namespace: record.Namespace, Name: name}, &secret); apierrors.IsNotFound(err) {
		return registration.Condition{Reason: "CertificateSecretPending", Message: fmt.Sprintf("Secret %s is not available yet", name)}, nil
	} else if err != nil {
		return registration.Condition{}, err
	}
	if secret.Annotations[certificateNameAnnotation] != name || secret.Labels[RecordUIDLabel] != record.UID.String() ||
		secret.Labels[CredentialIDLabel] != status.CredentialID || secret.Type != corev1.SecretTypeTLS {
		return registration.Condition{Reason: "CertificateSecretPending", Message: fmt.Sprintf("Secret %s is not yet cert-manager's Secret for this credential", name)}, nil
	}
	for _, key := range []string{corev1.TLSCertKey, corev1.TLSPrivateKeyKey} {
		if len(secret.Data[key]) == 0 {
			return registration.Condition{Reason: "CertificateSecretPending", Message: fmt.Sprintf("Secret %s is missing %s", name, key)}, nil
		}
	}
	return registration.Condition{True: true, Reason: "Issued", Message: fmt.Sprintf("Secret %s holds credential %s", name, status.CredentialID)}, nil
}

// deleteSuperseded removes the record's earlier generations once the current one is issued:
// Certificates first, then each Secret whose Certificate is gone or going. It reports whether any
// remain.
func (r *Reconciler) deleteSuperseded(ctx context.Context, record registration.Registration, keep string) (bool, error) {
	byRecord := client.MatchingLabels{RecordUIDLabel: record.UID.String()}
	certificates := &unstructured.UnstructuredList{}
	certificates.SetGroupVersionKind(certificateListGVK)
	if err := r.APIReader.List(ctx, certificates, client.InNamespace(record.Namespace), byRecord); err != nil {
		return false, err
	}
	remaining := map[string]bool{}
	for i := range certificates.Items {
		certificate := &certificates.Items[i]
		if certificate.GetName() == keep || !r.ownsCertificate(certificate, record) {
			continue
		}
		remaining[certificate.GetName()] = true
		if certificate.GetDeletionTimestamp().IsZero() {
			uid := certificate.GetUID()
			if err := r.Client.Delete(ctx, certificate, client.Preconditions{UID: &uid}); err != nil && !apierrors.IsNotFound(err) {
				return false, err
			}
		}
	}
	secrets := &corev1.SecretList{}
	if err := r.APIReader.List(ctx, secrets, client.InNamespace(record.Namespace), byRecord); err != nil {
		return false, err
	}
	pending := len(remaining) > 0
	for i := range secrets.Items {
		secret := &secrets.Items[i]
		if secret.Name == keep {
			continue
		}
		pending = true
		if err := r.deleteIssuedSecret(ctx, secret); err != nil {
			return false, err
		}
	}
	return pending, nil
}

// sweep removes the Secrets of namespace's records that are gone, once their Certificate is:
// cert-manager sets no owner on a Secret, so nothing else would remove it.
func (r *Reconciler) sweep(ctx context.Context, namespace string) (ctrl.Result, error) {
	records, err := r.Registrations.List(ctx, namespace)
	if err != nil {
		return ctrl.Result{}, err
	}
	live := map[string]bool{}
	for _, record := range records {
		live[record.UID.String()] = true
	}
	issued, err := labels.NewRequirement(RecordUIDLabel, selection.Exists, nil)
	if err != nil {
		return ctrl.Result{}, err
	}
	secrets := &corev1.SecretList{}
	if err := r.APIReader.List(ctx, secrets, client.InNamespace(namespace), client.MatchingLabelsSelector{Selector: labels.NewSelector().Add(*issued)}); err != nil {
		return ctrl.Result{}, err
	}
	pending := false
	for i := range secrets.Items {
		secret := &secrets.Items[i]
		if live[secret.Labels[RecordUIDLabel]] {
			continue
		}
		certificate := NewCertificate()
		err := r.APIReader.Get(ctx, client.ObjectKeyFromObject(secret), certificate)
		if err == nil {
			// Its Certificate would reissue it: wait for SweepRevoked to delete that.
			pending = true
			continue
		}
		if err != nil && !apierrors.IsNotFound(err) {
			return ctrl.Result{}, err
		}
		if err := r.deleteIssuedSecret(ctx, secret); err != nil {
			return ctrl.Result{}, err
		}
	}
	if pending {
		return ctrl.Result{RequeueAfter: retry}, nil
	}
	return ctrl.Result{}, nil
}

// deleteIssuedSecret deletes a Secret cert-manager issued for a workload Certificate, refusing
// anything else that carries the label. The UID precondition keeps a Secret recreated between the
// read and the delete.
func (r *Reconciler) deleteIssuedSecret(ctx context.Context, secret *corev1.Secret) error {
	if secret.Annotations[certificateNameAnnotation] != secret.Name || secret.Type != corev1.SecretTypeTLS || !strings.HasPrefix(secret.Name, "svid-") {
		return nil
	}
	uid := secret.UID
	if err := r.Client.Delete(ctx, secret, client.Preconditions{UID: &uid}); err != nil && !apierrors.IsNotFound(err) {
		return err
	}
	return nil
}

func newCredentialID() (string, error) {
	var id [16]byte
	if _, err := rand.Read(id[:]); err != nil {
		return "", fmt.Errorf("generate a credential ID: %w", err)
	}
	return hex.EncodeToString(id[:]), nil
}

func validCredentialID(id string) bool {
	return len(id) == 32 && strings.Trim(id, "0123456789abcdef") == ""
}
