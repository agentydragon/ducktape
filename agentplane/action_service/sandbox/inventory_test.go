package sandbox

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	"github.com/agentydragon/ducktape/agentplane/identity/credentials/registration"
	"github.com/agentydragon/ducktape/agentplane/identity/credentials/requester"
	"github.com/agentydragon/ducktape/agentplane/identity/credentials/resolver"
	workloadidentitytesting "github.com/agentydragon/ducktape/agentplane/identity/credentials/testing"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
)

// An Identity's box runs on the group namespace's default ServiceAccount, in a group outside the policy namespace that
// holds the Identity. Its SVID resolves to the Identity, with the box as its Pod, as the egress proxy and the services
// resolve a Sandbox's: the box acts as the Identity, by the Identity's bindings. Nothing owns its record, so the box
// outlives the Identity until it is disposed of: deleting the Identity revokes the SVID and deletes nothing. Neither a
// same-named successor Identity nor a same-named account reaches the box, or creates one of its name while it stands.
func TestAnIdentitysBoxOutlivesTheIdentityWithItsCredentialRevoked(t *testing.T) {
	ctx := t.Context()
	f := newFixture(t, nil)
	agent := f.caller
	inventory := f.inventory()
	if _, err := f.create(t, inventory, agent, "box", testTemplate); err != nil {
		t.Fatal(err)
	}
	f.issuance.Settle(t)
	pod := f.pod(t, agent, "box")
	record := f.record(t, agent, "box")
	if pod.Spec.ServiceAccountName != "default" {
		t.Errorf("the box runs as %q, want the default ServiceAccount", pod.Spec.ServiceAccountName)
	}
	if len(pod.OwnerReferences) != 0 || pod.Annotations[registrationUIDAnnotation] != record.UID.String() {
		t.Errorf("the box is owned by %v and pins %q, want no owner and its registration %s",
			pod.OwnerReferences, pod.Annotations[registrationUIDAnnotation], record.UID)
	}
	if pod.Labels["app.kubernetes.io/name"] != "test-box" {
		t.Errorf("the box's labels %v dropped the template's", pod.Labels)
	}
	if subject := record.Subject; subject != (registration.Identity{Name: agent.Name, UID: types.UID(agent.UID)}) {
		t.Errorf("the box's record names %+v, want the Identity", subject)
	}
	resolves := f.resolver(t)
	leaf := f.leaf(t, record)
	peer, err := resolves.Resolve(ctx, leaf)
	if err != nil || peer.Subject != (registration.Identity{Name: agent.Name, UID: types.UID(agent.UID)}) || peer.Pod == nil || peer.Pod.UID != pod.UID {
		t.Errorf("the box's SVID resolves to %+v, %v; want the Identity and Pod %s", peer, err, pod.UID)
	}
	if boxes, err := inventory.List(ctx, agent); err != nil || len(boxes) != 1 {
		t.Errorf("the Identity lists %v, %v", boxes, err)
	}

	successor := f.identities.ReplaceIdentityAndWait(t, auth.Identity{Name: agent.Name, UID: agent.UID})
	if peer, err := resolves.Resolve(ctx, leaf); !errors.Is(err, resolver.ErrRefused) {
		t.Errorf("the deleted Identity's box SVID resolves to %+v, %v; want it refused", peer, err)
	}
	for name, other := range map[string]Identity{"the successor Identity": {Name: successor.Name, UID: successor.UID}} {
		var foreign *ForeignError
		if _, err := inventory.Get(ctx, other, "box"); !errors.As(err, &foreign) {
			t.Errorf("%s: Get() = %v, want a ForeignError", name, err)
		}
		if boxes, err := inventory.List(ctx, other); err != nil || len(boxes) != 0 {
			t.Errorf("%s lists %v, %v", name, boxes, err)
		}
		if _, err := f.create(t, inventory, other, "box", testTemplate); !errors.As(err, &foreign) {
			t.Errorf("%s: Create() = %v, want a ForeignError", name, err)
		}
		if existed, err := inventory.Dispose(ctx, other, "box"); !errors.As(err, &foreign) || existed {
			t.Errorf("%s: Dispose() = %t, %v; want a ForeignError", name, existed, err)
		}
	}
	if kept := f.pod(t, agent, "box"); kept.UID != pod.UID {
		t.Errorf("the box is now Pod %s, want %s", kept.UID, pod.UID)
	}
	if kept := f.record(t, agent, "box"); kept.UID != record.UID || kept.Subject.UID != types.UID(agent.UID) {
		t.Errorf("the box's record is now %s for %+v, want %s for the deleted Identity", kept.UID, kept.Subject, record.UID)
	}

	if existed, err := inventory.Dispose(ctx, agent, "box"); err != nil || !existed {
		t.Fatalf("Dispose() = %t, %v", existed, err)
	}
	f.revoked(t, record.Name)
}

// The box's record names its caller and binds its Pod, whose sidecar alone mounts the credential issued for it.
func TestABoxPresentsACredentialOfItsOwnFromItsSidecarAlone(t *testing.T) {
	f := newFixture(t, nil)
	if _, err := f.create(t, f.inventory(), f.caller, "box", testTemplate); err != nil {
		t.Fatal(err)
	}
	f.issuance.Settle(t)
	pod := f.pod(t, f.caller, "box")
	record := f.record(t, f.caller, "box")
	if record.Subject != callerIdentity(f.caller) || record.Binding != (registration.Pod{Name: pod.Name, UID: pod.UID}) {
		t.Errorf("the record asks for %+v bound to %+v, want the caller bound to box %s", record.Subject, record.Binding, pod.UID)
	}
	if accepted := record.Status.Accepted; accepted != (registration.PodIncarnation{UID: pod.UID}) || pod.Labels[credentialLabel] != record.Status.CredentialID {
		t.Errorf("the record accepted %v for %s; the box was started with %s", accepted, record.Status.CredentialID, pod.Labels[credentialLabel])
	}
	volume := one(t, pod.Spec.Volumes, func(volume corev1.Volume) bool { return volume.Name == svidVolume })
	if volume.Secret == nil || volume.Secret.SecretName != record.Status.SecretName {
		t.Errorf("the SVID volume is %+v, want the record's Secret %s", volume.VolumeSource, record.Status.SecretName)
	}
	for _, container := range pod.Spec.Containers {
		mounts := slices.ContainsFunc(container.VolumeMounts, func(mount corev1.VolumeMount) bool { return mount.Name == svidVolume })
		if mounts != (container.Name == egressSidecar) {
			t.Errorf("container %s mounts the SVID: %t", container.Name, mounts)
		}
	}
}

func TestABoxPinsOnlyAValidRegistrationUID(t *testing.T) {
	const registrationUID = "5407a509-c30d-41de-ae5c-92e20ee34253"
	pod := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{
		Name: "test-box",
		Annotations: map[string]string{
			registrationUIDAnnotation: registrationUID,
		},
	}}
	if got := (&Inventory{}).boxRecordUID(pod); got != types.UID(registrationUID) {
		t.Errorf("box registration UID = %q, want %q", got, registrationUID)
	}
	for _, invalid := range []string{"", "not-a-uuid", "00000000-0000-0000-0000-000000000000"} {
		pod.Annotations[registrationUIDAnnotation] = invalid
		if got := (&Inventory{}).boxRecordUID(pod); got != "" {
			t.Errorf("trusted invalid registration UID %q", got)
		}
	}
}

// A box made from a template with no egress sidecar has nothing that could present a credential, and mounts none.
func TestAnOfflineBoxMountsNoCredential(t *testing.T) {
	f := newFixture(t, func(spec *corev1.PodSpec) { spec.Containers = spec.Containers[:1] })
	if _, err := f.create(t, f.inventory(), f.caller, "box", testTemplate); err != nil {
		t.Fatal(err)
	}
	if pod := f.pod(t, f.caller, "box"); slices.ContainsFunc(pod.Spec.Volumes, func(volume corev1.Volume) bool { return volume.Name == svidVolume }) {
		t.Errorf("the offline box has the SVID volume: %+v", pod.Spec.Volumes)
	}
}

// Disposing revokes the box's credential, and the next box of the name gets another: the verifier accepts the
// box's SVID and refuses the earlier box's.
func TestARecreatedBoxsCredentialReplacesTheDisposedOnes(t *testing.T) {
	f := newFixture(t, nil)
	resolves := f.resolver(t)
	inventory := f.inventory()
	if _, err := f.create(t, inventory, f.caller, "box", testTemplate); err != nil {
		t.Fatal(err)
	}
	f.issuance.Settle(t)
	first := f.pod(t, f.caller, "box")
	firstLeaf := f.leaf(t, f.record(t, f.caller, "box"))
	peer, err := resolves.Resolve(t.Context(), firstLeaf)
	if err != nil {
		t.Fatal(err)
	}
	if subject := peer.Subject; subject.Name != f.caller.Name || subject.UID != types.UID(f.caller.UID) || peer.Pod == nil || peer.Pod.UID != first.UID {
		t.Errorf("the box's SVID resolves to %+v, want its caller and Pod %s", peer, first.UID)
	}

	if existed, err := inventory.Dispose(t.Context(), f.caller, "box"); err != nil || !existed {
		t.Fatalf("Dispose() = %t, %v", existed, err)
	}
	f.revoked(t, first.Name)
	if _, err := resolves.Resolve(t.Context(), firstLeaf); !errors.Is(err, resolver.ErrRefused) {
		t.Errorf("the disposed box's SVID resolves: %v", err)
	}

	if _, err := f.create(t, inventory, f.caller, "box", testTemplate); err != nil {
		t.Fatal(err)
	}
	f.issuance.Settle(t)
	second := f.pod(t, f.caller, "box")
	record := f.record(t, f.caller, "box")
	if second.Labels[credentialLabel] == first.Labels[credentialLabel] || record.Status.CredentialID != second.Labels[credentialLabel] {
		t.Errorf("the recreated box runs with credential %s after %s; its record issues %s",
			second.Labels[credentialLabel], first.Labels[credentialLabel], record.Status.CredentialID)
	}
	if _, err := resolves.Resolve(t.Context(), firstLeaf); !errors.Is(err, resolver.ErrRefused) {
		t.Errorf("the earlier box's SVID resolves against its successor's record: %v", err)
	}
	if peer, err := resolves.Resolve(t.Context(), f.leaf(t, record)); err != nil || peer.Pod == nil || peer.Pod.UID != second.UID {
		t.Errorf("the recreated box's SVID resolves to %+v, %v; want Pod %s", peer, err, second.UID)
	}
}

func TestDisposeBeforeFirstBindRevokesTheIssuedCredentialAndRetriesIdempotently(t *testing.T) {
	f := newFixture(t, nil)
	inventory := f.inventory()
	template, err := inventory.Template(t.Context(), testTemplate)
	if err != nil {
		t.Fatal(err)
	}
	if err := workloadidentitytesting.While(t, f.issuance, func() error {
		return inventory.stamp(t.Context(), f.caller, "box", testTemplate, template)
	}); err != nil {
		t.Fatal(err)
	}
	pod := f.pod(t, f.caller, "box")
	record := f.record(t, f.caller, "box")
	if record.Binding != nil || record.Status.CredentialID != pod.Labels[credentialLabel] {
		t.Fatalf("pre-bind record binds %+v for Pod %s with credential %s", record.Binding, pod.UID, pod.Labels[credentialLabel])
	}

	if existed, err := inventory.Dispose(t.Context(), f.caller, "box"); err != nil || !existed {
		t.Fatalf("Dispose before first bind = %t, %v", existed, err)
	}
	f.revoked(t, record.Name)
	if existed, err := inventory.Dispose(t.Context(), f.caller, "box"); err != nil || existed {
		t.Fatalf("idempotent Dispose retry = %t, %v", existed, err)
	}
}

func TestDisposeDoesNotDeleteABoxWhoseRegistrationHasChanged(t *testing.T) {
	f := newFixture(t, nil)
	inventory := f.inventory()
	if _, err := f.create(t, inventory, f.caller, "box", testTemplate); err != nil {
		t.Fatal(err)
	}
	f.issuance.Settle(t)
	pod := f.pod(t, f.caller, "box")
	record := f.record(t, f.caller, "box")
	rotatedCredential := strings.Repeat("a", 32)
	status := record.Status
	status.CredentialID = rotatedCredential
	f.identities.ReportWorkload(t, record.Namespace, record.Name, status)

	if existed, err := inventory.Dispose(t.Context(), f.caller, "box"); existed || !errors.Is(err, requester.ErrRecordChanged) {
		t.Fatalf("Dispose after registration rotation = %t, %v; want a retryable change error", existed, err)
	}
	if kept := f.pod(t, f.caller, "box"); kept.UID != pod.UID {
		t.Fatalf("Dispose deleted the box with changed registration: Pod UID %s, want %s", kept.UID, pod.UID)
	}
	if kept := f.record(t, f.caller, "box"); kept.UID != record.UID || kept.Status.CredentialID != rotatedCredential {
		t.Fatalf("Dispose changed the rotated registration: %+v", kept)
	}
}

// interposedRevoke runs before once, just before the first Revoke.
type interposedRevoke struct {
	requester.Lifecycle
	before func()
}

func (r *interposedRevoke) Revoke(ctx context.Context, owner requester.Owner) error {
	if r.before != nil {
		before := r.before
		r.before = nil
		before()
	}
	return r.Lifecycle.Revoke(ctx, owner)
}

func TestLateDisposeAfterPodGoneStillRevokesItsPinnedRegistration(t *testing.T) {
	f := newFixture(t, nil)
	if _, err := f.create(t, f.inventory(), f.caller, "box", testTemplate); err != nil {
		t.Fatal(err)
	}
	f.issuance.Settle(t)
	oldPod := f.pod(t, f.caller, "box")
	oldRecord := f.record(t, f.caller, "box")

	late := &interposedRevoke{Lifecycle: f.registrations()}
	late.before = func() {
		uid := oldPod.UID
		if err := server.Clientset.CoreV1().Pods(f.binding.Namespace).Delete(t.Context(), oldPod.Name,
			metav1.DeleteOptions{Preconditions: &metav1.Preconditions{UID: &uid}}); err != nil {
			t.Fatal(err)
		}
	}
	inventory := f.inventoryWith(late)
	if existed, err := inventory.Dispose(t.Context(), f.caller, "box"); err != nil || existed {
		t.Fatalf("late Dispose after Pod deletion = %t, %v; want already gone", existed, err)
	}
	f.revoked(t, oldRecord.Name)
}

func TestLateDisposeAfterReplacementKeepsTheSuccessorBox(t *testing.T) {
	f := newFixture(t, nil)
	if _, err := f.create(t, f.inventory(), f.caller, "box", testTemplate); err != nil {
		t.Fatal(err)
	}
	f.issuance.Settle(t)
	oldPod := f.pod(t, f.caller, "box")
	oldCredential := oldPod.Labels[credentialLabel]

	late := &interposedRevoke{Lifecycle: f.registrations()}
	late.before = func() {
		uid := oldPod.UID
		if err := server.Clientset.CoreV1().Pods(f.binding.Namespace).Delete(t.Context(), oldPod.Name,
			metav1.DeleteOptions{Preconditions: &metav1.Preconditions{UID: &uid}}); err != nil {
			t.Fatal(err)
		}
		if _, err := f.create(t, f.inventory(), f.caller, "box", testTemplate); err != nil {
			t.Fatal(err)
		}
		f.issuance.Settle(t)
	}
	inventory := f.inventoryWith(late)
	if existed, err := inventory.Dispose(t.Context(), f.caller, "box"); err != nil || existed {
		t.Fatalf("late Dispose = %t, %v; the replaced Pod must count as already gone", existed, err)
	}
	keptPod := f.pod(t, f.caller, "box")
	keptRecord := f.record(t, f.caller, "box")
	if keptPod.UID == oldPod.UID || keptPod.Labels[credentialLabel] == oldCredential ||
		registration.IncarnationOf(keptRecord.Binding) != (registration.PodIncarnation{UID: keptPod.UID}) ||
		keptRecord.Status.CredentialID != keptPod.Labels[credentialLabel] {
		t.Fatalf("late Dispose changed successor Pod %s / record %+v", keptPod.UID, keptRecord)
	}
}

// A record that has moved to a credential the box does not hold is left unbound, rather than accepting for the box an
// ID it never had.
func TestABoxIsNotBoundToACredentialItWasNotStartedWith(t *testing.T) {
	f := newFixture(t, nil)
	inventory := f.inventory()
	if _, err := f.create(t, inventory, f.caller, "box", testTemplate); err != nil {
		t.Fatal(err)
	}
	f.issuance.Settle(t)
	credentials := f.registrations()
	// Unbinding the record, as a create of the name that found no box would, rotates its credential.
	if _, err := credentials.Ensure(t.Context(), credentialOwner(f.binding.Namespace, f.caller, "box")); err != nil {
		t.Fatal(err)
	}
	f.issuance.Settle(t)
	if _, err := f.create(t, inventory, f.caller, "box", testTemplate); err != nil {
		t.Fatal(err)
	}
	if record := f.record(t, f.caller, "box"); record.Binding != nil || record.Status.CredentialID == f.pod(t, f.caller, "box").Labels[credentialLabel] {
		t.Errorf("the record binds %+v issuing %s; want it unbound, issuing a credential the box was not started with",
			record.Binding, record.Status.CredentialID)
	}
}

func TestTemplatesCannotProjectServiceAccountTokens(t *testing.T) {
	tokenMountedIn := func(container int) func(*corev1.PodSpec) {
		return func(spec *corev1.PodSpec) {
			spec.Volumes = []corev1.Volume{{Name: "test-token", VolumeSource: corev1.VolumeSource{Projected: &corev1.ProjectedVolumeSource{
				Sources: []corev1.VolumeProjection{{ServiceAccountToken: &corev1.ServiceAccountTokenProjection{Path: "token"}}},
			}}}}
			spec.Containers[container].VolumeMounts = []corev1.VolumeMount{{Name: "test-token", MountPath: "/var/run/test"}}
		}
	}
	for _, test := range []struct {
		name    string
		edit    func(*corev1.PodSpec)
		refused bool
	}{
		{"offline without the egress sidecar", func(spec *corev1.PodSpec) { spec.Containers = spec.Containers[:1] }, false},
		{"offline workload mounting a token", func(spec *corev1.PodSpec) {
			spec.Containers = spec.Containers[:1]
			tokenMountedIn(0)(spec)
		}, true},
		{"automounting a token", func(spec *corev1.PodSpec) { spec.AutomountServiceAccountToken = nil }, true},
		{"mounting a token in the workload", tokenMountedIn(0), true},
		{"mounting a token in the egress sidecar", tokenMountedIn(1), true},
		{"defining the SVID volume", func(spec *corev1.PodSpec) {
			spec.Volumes = []corev1.Volume{{Name: svidVolume, VolumeSource: corev1.VolumeSource{EmptyDir: &corev1.EmptyDirVolumeSource{}}}}
		}, true},
		{"mounting at the SVID's path", func(spec *corev1.PodSpec) {
			spec.Volumes = []corev1.Volume{{Name: "test-other", VolumeSource: corev1.VolumeSource{EmptyDir: &corev1.EmptyDirVolumeSource{}}}}
			spec.Containers[0].VolumeMounts = []corev1.VolumeMount{{Name: "test-other", MountPath: svidMountPath}}
		}, true},
	} {
		t.Run(test.name, func(t *testing.T) {
			err := newFixture(t, test.edit).inventory().CheckTemplates(t.Context())
			var refusal *TemplateError
			if errors.As(err, &refusal) != test.refused || (!test.refused && err != nil) {
				t.Errorf("CheckTemplates() = %v; refusal wanted: %t", err, test.refused)
			}
		})
	}
}

func TestAMissingTemplateFailsTheCheck(t *testing.T) {
	f := newFixture(t, nil)
	f.binding.Templates["missing-template"] = "a box with no template"
	if err := f.inventory().CheckTemplates(t.Context()); !apierrors.IsNotFound(err) {
		t.Errorf("CheckTemplates() = %v, want the API server's NotFound", err)
	}
}

func TestATemplateThisDeploymentDoesNotOfferIsRefused(t *testing.T) {
	f := newFixture(t, nil)
	var unavailable *UnavailableError
	if _, err := f.create(t, f.inventory(), f.caller, "box", "unoffered"); !errors.As(err, &unavailable) {
		t.Errorf("Create() = %v, want an UnavailableError", err)
	}
	if _, err := f.inventory().Template(t.Context(), "unoffered"); !errors.As(err, &unavailable) {
		t.Errorf("Template() = %v, want an UnavailableError", err)
	}
}

func TestCreatingAnExistingBoxReturnsItWithoutStampingAnother(t *testing.T) {
	f := newFixture(t, nil)
	if _, err := f.create(t, f.inventory(), f.caller, "box", testTemplate); err != nil {
		t.Fatal(err)
	}
	first := f.pod(t, f.caller, "box")
	f.report(t, f.caller, "box", ready)
	again, err := f.create(t, f.inventory(), f.caller, "box", testTemplate)
	if err != nil {
		t.Fatal(err)
	}
	if second := f.pod(t, f.caller, "box"); second.UID != first.UID {
		t.Errorf("the box was stamped again: %s replaced %s", second.UID, first.UID)
	}
	if again.Phase == nil || *again.Phase != string(corev1.PodRunning) {
		t.Errorf("Create() reports phase %v, want the existing box's Running", again.Phase)
	}
}

// A full namespace quota refuses the Pod outright, and the caller can act on that by disposing of boxes it has
// finished with.
func TestARefusedCreateSaysWhatTheAPIServerSaid(t *testing.T) {
	f := newFixture(t, nil)
	quotas := server.Clientset.CoreV1().ResourceQuotas(f.binding.Namespace)
	none := corev1.ResourceList{corev1.ResourcePods: resource.MustParse("0")}
	quota, err := quotas.Create(t.Context(), &corev1.ResourceQuota{
		ObjectMeta: metav1.ObjectMeta{Name: "test-quota"}, Spec: corev1.ResourceQuotaSpec{Hard: none},
	}, metav1.CreateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	// What the quota controller, which does not run here, would write.
	quota.Status = corev1.ResourceQuotaStatus{Hard: none, Used: none}
	if _, err := quotas.UpdateStatus(t.Context(), quota, metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
	_, err = f.create(t, f.inventory(), f.caller, "box", testTemplate)
	var unavailable *UnavailableError
	if !errors.As(err, &unavailable) || !strings.Contains(unavailable.Message, "exceeded quota: test-quota") {
		t.Errorf("Create() = %v, want an UnavailableError carrying the API server's refusal", err)
	}
}

func TestAnotherCallersBoxOfThatNameIsNotReached(t *testing.T) {
	for _, test := range []struct {
		name   string
		labels func(other Identity) map[string]string
	}{
		{"another caller's box", func(other Identity) map[string]string { return boxLabels(other, "box", testTemplate) }},
		{"a Pod no Action made", func(Identity) map[string]string { return map[string]string{nameLabel: "box"} }},
	} {
		t.Run(test.name, func(t *testing.T) {
			f := newFixture(t, nil)
			other := workloadIdentity(t, f.identities, "test-other")
			_, err := server.Clientset.CoreV1().Pods(f.binding.Namespace).Create(t.Context(), &corev1.Pod{
				ObjectMeta: metav1.ObjectMeta{Name: objectName(f.caller, "box"), Labels: test.labels(other)},
				Spec:       corev1.PodSpec{Containers: []corev1.Container{{Name: "workspace", Image: "registry.test/unused"}}},
			}, metav1.CreateOptions{})
			if err != nil {
				t.Fatal(err)
			}
			var foreign *ForeignError
			if _, err := f.inventory().Get(t.Context(), f.caller, "box"); !errors.As(err, &foreign) {
				t.Errorf("Get() = %v, want a ForeignError", err)
			}
			if _, err := f.inventory().Dispose(t.Context(), f.caller, "box"); !errors.As(err, &foreign) {
				t.Errorf("Dispose() = %v, want a ForeignError", err)
			}
		})
	}
}

// A same-named Identity cannot adopt a box from the ServiceAccount-keyed format used before the cutover.
func TestAnIdentityDoesNotAdoptALegacyServiceAccountBox(t *testing.T) {
	f := newFixture(t, nil)
	legacyOwner := metav1.OwnerReference{
		APIVersion: "agentplane.allegedly.works/v1alpha1", Kind: "WorkloadCredential",
		Name: objectName(f.caller, "box"), UID: types.UID("legacy-record-uid"), Controller: new(true),
	}
	legacyLabels := map[string]string{
		managedLabel: "true", labelPrefix + "caller": f.caller.Name,
		labelPrefix + "caller-namespace": f.binding.Namespace,
		templateLabel:                    testTemplate, nameLabel: "box", credentialLabel: "legacy-credential",
	}
	legacy := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{
		Namespace: f.binding.Namespace, Name: objectName(f.caller, "box"),
		Labels: legacyLabels, OwnerReferences: []metav1.OwnerReference{legacyOwner},
	}, Spec: corev1.PodSpec{
		ServiceAccountName: f.caller.Name,
		Containers:         []corev1.Container{{Name: "workspace", Image: "registry.test/legacy"}},
	}}
	created, err := server.Clientset.CoreV1().Pods(f.binding.Namespace).Create(t.Context(), legacy, metav1.CreateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	inventory := f.inventory()

	if boxes, err := inventory.List(t.Context(), f.caller); err != nil || len(boxes) != 0 {
		t.Errorf("List() = %v, %v; want no legacy account box", boxes, err)
	}
	var foreign *ForeignError
	if _, err := inventory.Get(t.Context(), f.caller, "box"); !errors.As(err, &foreign) {
		t.Errorf("Get() = %v, want a ForeignError", err)
	}
	if _, err := inventory.Create(t.Context(), f.caller, "box", testTemplate); !errors.As(err, &foreign) {
		t.Errorf("Create() = %v, want a ForeignError", err)
	}
	if existed, err := inventory.Dispose(t.Context(), f.caller, "box"); !errors.As(err, &foreign) || existed {
		t.Errorf("Dispose() = %t, %v; want a ForeignError without deletion", existed, err)
	}

	got, err := server.Clientset.CoreV1().Pods(f.binding.Namespace).Get(t.Context(), legacy.Name, metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if got.UID != created.UID || got.Spec.ServiceAccountName != created.Spec.ServiceAccountName ||
		!reflect.DeepEqual(got.Labels, created.Labels) || !reflect.DeepEqual(got.OwnerReferences, created.OwnerReferences) {
		t.Errorf("legacy box changed: UID=%s ServiceAccount=%s labels=%v owners=%v", got.UID, got.Spec.ServiceAccountName, got.Labels, got.OwnerReferences)
	}
}

func TestAListHoldsOnlyTheCallersBoxes(t *testing.T) {
	f := newFixture(t, nil)
	other := workloadIdentity(t, f.identities, "test-other")
	for _, caller := range []struct {
		identity Identity
		box      string
	}{{f.caller, "mine"}, {other, "theirs"}} {
		if _, err := f.create(t, f.inventory(), caller.identity, caller.box, testTemplate); err != nil {
			t.Fatal(err)
		}
	}
	boxes, err := f.inventory().List(t.Context(), f.caller)
	if err != nil {
		t.Fatal(err)
	}
	if len(boxes) != 1 || boxes[0].Name != "mine" {
		t.Errorf("List() = %v, want only the caller's box", boxes)
	}
}

// The operator sees every caller's boxes with the Identity incarnation that created each, and disposes of one as that
// incarnation, though the Identity is gone. A Pod without an Identity's labels is not listed.
func TestTheOperatorListsEveryCallersBoxesAndDisposesOfAGoneIdentitys(t *testing.T) {
	f := newFixture(t, nil)
	other := workloadIdentity(t, f.identities, "test-other")
	inventory := f.inventory()
	for _, caller := range []struct {
		identity Identity
		box      string
	}{{f.caller, "mine"}, {other, "theirs"}} {
		if _, err := f.create(t, inventory, caller.identity, caller.box, testTemplate); err != nil {
			t.Fatal(err)
		}
	}
	_, err := server.Clientset.CoreV1().Pods(f.binding.Namespace).Create(t.Context(), &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: "test-unkeyed", Labels: map[string]string{managedLabel: "true", nameLabel: "unkeyed"}},
		Spec:       corev1.PodSpec{Containers: []corev1.Container{{Name: "workspace", Image: "registry.test/unused"}}},
	}, metav1.CreateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	record := f.record(t, other, "theirs")
	f.identities.DeleteOutOfBandAndWait(t, auth.Identity{Name: other.Name, UID: other.UID})

	boxes, err := inventory.Boxes(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	listed := map[Identity]string{}
	for _, box := range boxes {
		listed[box.Caller] = box.Name
	}
	if want := map[Identity]string{f.caller: "mine", other: "theirs"}; len(boxes) != 2 || !reflect.DeepEqual(listed, want) {
		t.Errorf("Boxes() = %+v, want %v", boxes, want)
	}
	theirs := one(t, boxes, func(box Box) bool { return box.Caller == other })
	if disposed, err := inventory.Dispose(t.Context(), theirs.Caller, theirs.Name); err != nil || !disposed {
		t.Fatalf("Dispose() of the gone Identity's box = %t, %v", disposed, err)
	}
	f.revoked(t, record.Name)
	if _, err := server.Clientset.CoreV1().Pods(f.binding.Namespace).Get(t.Context(), objectName(other, "theirs"), metav1.GetOptions{}); !apierrors.IsNotFound(err) {
		t.Errorf("the disposed box's Pod: %v, want it gone", err)
	}
}

// Changes signals once its watch has started, and then for each change to a box's Pod, so a reader of Boxes after
// each signal sees the change.
func TestChangesSignalsAChangeToABoxsPod(t *testing.T) {
	f := newFixture(t, nil)
	inventory := f.inventory()
	if _, err := f.create(t, inventory, f.caller, "box", testTemplate); err != nil {
		t.Fatal(err)
	}
	changes := inventory.Changes(t.Context())
	<-changes
	f.report(t, f.caller, "box", ready)
	for running := false; !running; {
		<-changes
		boxes, err := inventory.Boxes(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		box := one(t, boxes, func(box Box) bool { return box.Name == "box" })
		running = box.Phase != nil && *box.Phase == string(corev1.PodRunning)
	}
}

// An evicted box's Pod says why in its own status, beside its conditions.
func TestAnEvictedBoxSaysWhatItRanOutOf(t *testing.T) {
	f := newFixture(t, nil)
	if _, err := f.create(t, f.inventory(), f.caller, "box", testTemplate); err != nil {
		t.Fatal(err)
	}
	const evicted = "test eviction message"
	f.report(t, f.caller, "box", corev1.PodStatus{Phase: corev1.PodFailed, Reason: "Evicted", Message: evicted})
	box, err := f.inventory().Get(t.Context(), f.caller, "box")
	if err != nil {
		t.Fatal(err)
	}
	if box.Reason == nil || *box.Reason != "Evicted" || box.Message == nil || *box.Message != evicted {
		t.Errorf("an evicted box reports reason %v, message %v", box.Reason, box.Message)
	}
}

func TestDisposingDeletesTheBoxOnce(t *testing.T) {
	f := newFixture(t, nil)
	if _, err := f.create(t, f.inventory(), f.caller, "box", testTemplate); err != nil {
		t.Fatal(err)
	}
	for _, existed := range []bool{true, false} {
		if got, err := f.inventory().Dispose(t.Context(), f.caller, "box"); err != nil || got != existed {
			t.Errorf("Dispose() = %t, %v; want %t", got, err, existed)
		}
	}
	var unavailable *UnavailableError
	if _, err := f.inventory().Get(t.Context(), f.caller, "box"); !errors.As(err, &unavailable) {
		t.Errorf("Get() of a disposed box = %v, want an UnavailableError", err)
	}
}

// A Pod reports more than readiness, and summarising it here would drop the rest: an unschedulable box and one still
// pulling its image are both not Ready.
func TestEveryConditionReachesTheCallerAsKubernetesWroteIt(t *testing.T) {
	f := newFixture(t, nil)
	if _, err := f.create(t, f.inventory(), f.caller, "box", testTemplate); err != nil {
		t.Fatal(err)
	}
	unschedulable := metav1.NewTime(time.Date(2026, 9, 19, 9, 49, 30, 0, time.UTC))
	f.report(t, f.caller, "box", corev1.PodStatus{
		Phase: corev1.PodPending,
		Conditions: []corev1.PodCondition{
			{
				Type: corev1.PodScheduled, Status: corev1.ConditionFalse, Reason: "Unschedulable",
				Message: "0/3 nodes are available", LastTransitionTime: unschedulable,
			},
			{Type: corev1.PodReady, Status: corev1.ConditionFalse, Reason: "ContainersNotReady"},
		},
	})
	box, err := f.inventory().Get(t.Context(), f.caller, "box")
	if err != nil {
		t.Fatal(err)
	}
	want := []Condition{
		{
			Type: "PodScheduled", Status: "False", Reason: new("Unschedulable"), Message: new("0/3 nodes are available"),
			LastTransitionTime: &unschedulable.Time,
		},
		{Type: "Ready", Status: "False", Reason: new("ContainersNotReady")},
	}
	if !reflect.DeepEqual(box.Conditions, want) {
		t.Errorf("conditions = %#v, want %#v", box.Conditions, want)
	}
}

// Kubernetes has written no condition between the create call and the read that follows it.
func TestABoxWithNoConditionsYetReportsNone(t *testing.T) {
	f := newFixture(t, nil)
	box, err := f.create(t, f.inventory(), f.caller, "box", testTemplate)
	if err != nil {
		t.Fatal(err)
	}
	document, err := json.Marshal(box)
	if err != nil {
		t.Fatal(err)
	}
	var read struct {
		Conditions []Condition `json:"conditions"`
	}
	if err := json.Unmarshal(document, &read); err != nil || read.Conditions == nil || len(read.Conditions) != 0 {
		t.Errorf("a new box reads %s, want an empty list of conditions", document)
	}
}

func TestExecRunsInTheContainerKubectlExecWouldPick(t *testing.T) {
	for _, test := range []struct {
		name        string
		annotations map[string]string
		container   string
	}{
		{"the first", nil, "workspace"},
		{"the default", map[string]string{defaultContainerAnnotation: egressSidecar}, egressSidecar},
	} {
		t.Run(test.name, func(t *testing.T) {
			f := newFixture(t, nil)
			if _, err := f.create(t, f.inventory(), f.caller, "box", testTemplate); err != nil {
				t.Fatal(err)
			}
			pod := f.pod(t, f.caller, "box")
			pod.Annotations = test.annotations
			if _, err := server.Clientset.CoreV1().Pods(f.binding.Namespace).Update(t.Context(), pod, metav1.UpdateOptions{}); err != nil {
				t.Fatal(err)
			}
			f.report(t, f.caller, "box", ready)
			if _, err := f.inventory().Run(t.Context(), f.caller, "box", Script{Text: "true", TimeoutSeconds: 5, MaxOutputBytes: 100}); err != nil {
				t.Fatal(err)
			}
			want := []target{{types.NamespacedName{Namespace: f.binding.Namespace, Name: pod.Name}, test.container}}
			if !reflect.DeepEqual(f.exec.ran, want) {
				t.Errorf("ran in %v, want %v", f.exec.ran, want)
			}
		})
	}
}

func TestExecInABoxThatIsNotReadySaysWhy(t *testing.T) {
	f := newFixture(t, nil)
	if _, err := f.create(t, f.inventory(), f.caller, "box", testTemplate); err != nil {
		t.Fatal(err)
	}
	f.report(t, f.caller, "box", corev1.PodStatus{
		Phase: corev1.PodPending,
		Conditions: []corev1.PodCondition{{
			Type: corev1.PodReady, Status: corev1.ConditionFalse, Reason: "ContainersNotReady",
			Message: "containers with unready status: [workspace]",
		}},
	})
	_, err := f.inventory().Run(t.Context(), f.caller, "box", Script{Text: "true", TimeoutSeconds: 5, MaxOutputBytes: 100})
	var unavailable *UnavailableError
	if !errors.As(err, &unavailable) || !strings.Contains(unavailable.Message, "containers with unready status: [workspace]") {
		t.Errorf("Run() = %v, want an UnavailableError carrying the Ready condition's message", err)
	}
	if len(f.exec.ran) != 0 {
		t.Errorf("exec ran in %v", f.exec.ran)
	}
}
