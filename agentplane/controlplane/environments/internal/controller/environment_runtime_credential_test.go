package sandboxcontroller

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/environmentclaims"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/testing/testscheme"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/environmentapi"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/recordstore"
	recordstoretesting "github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/recordstore/testing"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/runtimecredentials"
	"github.com/agentydragon/ducktape/agentplane/identity/credentials/issuer"
	"github.com/agentydragon/ducktape/agentplane/identity/credentials/registration"
	"github.com/agentydragon/ducktape/agentplane/identity/credentials/requester"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	policyservicetesting "github.com/agentydragon/ducktape/agentplane/policy/testing/policyservice"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/serializer"
	"k8s.io/apimachinery/pkg/types"
	clienttesting "k8s.io/client-go/testing"
	kubevirtv1 "kubevirt.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
)

const runtimeCredentialTestSecret = "svid-test-0123456789abcdef0123456789abcdef"

// addCertificateKind registers cert-manager's Certificates, which the Policy Controller's provisioner writes in these
// tests.
func addCertificateKind(scheme *runtime.Scheme) {
	certificate := issuer.NewCertificate().GroupVersionKind()
	scheme.AddKnownTypeWithName(certificate, &unstructured.Unstructured{})
	scheme.AddKnownTypeWithName(certificate.GroupVersion().WithKind("CertificateList"), &unstructured.UnstructuredList{})
	metav1.AddToGroupVersion(scheme, certificate.GroupVersion())
}

// fakeCertManagerCreate creates obj; a Certificate is created Ready, with the Secret cert-manager
// would write, labelled from its secretTemplate.
func fakeCertManagerCreate(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.CreateOption) error {
	certificate, ok := obj.(*unstructured.Unstructured)
	if !ok || certificate.GroupVersionKind() != issuer.NewCertificate().GroupVersionKind() {
		return c.Create(ctx, obj, opts...)
	}
	certificate.Object["status"] = map[string]interface{}{"conditions": []interface{}{map[string]interface{}{"type": "Ready", "status": "True"}}}
	if err := c.Create(ctx, obj, opts...); err != nil {
		return err
	}
	labels, _, err := unstructured.NestedStringMap(certificate.Object, "spec", "secretTemplate", "labels")
	if err != nil {
		return err
	}
	return c.Create(ctx, &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{
			Namespace: certificate.GetNamespace(), Name: certificate.GetName(), Labels: labels,
			Annotations: map[string]string{"cert-manager.io/certificate-name": certificate.GetName()},
		},
		Type: corev1.SecretTypeTLS,
		Data: map[string][]byte{"tls.crt": []byte("test-cert"), "tls.key": []byte("test-key")},
	})
}

// issueCredential runs the Policy Controller's provisioner on r's registrations in the Sandbox's namespace until it
// settles.
func issueCredential(t *testing.T, r *Reconciler, environment client.ObjectKey) {
	t.Helper()
	for range 3 {
		policyOf(t, r).ProvisionWorkloads(t, r.Kube.client, environment.Namespace)
	}
}

// requestIssued asks for the Sandbox's credential, as the controller does, and issues it.
func requestIssued(t *testing.T, r *Reconciler, environment *environmentapi.Environment, binding registration.Binding) requester.Issued {
	t.Helper()
	for range 2 {
		credential, err := r.Credentials.Ensure(context.Background(), requester.Request{
			Owner:   runtimecredentials.Owner(environment),
			Subject: registration.Identity{Name: defaultTestIdentity, UID: types.UID(defaultIdentityOf(t, r).UID)},
			Binding: binding,
		})
		if err != nil {
			t.Fatal(err)
		}
		if issued, ok := credential.(requester.Issued); ok {
			return issued
		}
		if _, ok := credential.(requester.Pending); !ok {
			t.Fatalf("unexpected credential %T", credential)
		}
		issueCredential(t, r, client.ObjectKeyFromObject(environment))
	}
	t.Fatal("the credential stayed pending after issuance")
	return requester.Issued{}
}

// newCredentialReconciler is a controller over objects: each Sandbox among them is recorded as its row and set to
// what the row reads back, the rest are the API server's.
func newCredentialReconciler(t *testing.T, objects ...client.Object) (*Reconciler, client.WithWatch) {
	t.Helper()
	scheme := testscheme.New(t)
	addCertificateKind(scheme)
	rows, db := recordstoretesting.Listening(t)
	rememberRecordDatabase(t, rows, db)
	var others []client.Object
	var environments []*environmentapi.Environment
	for _, object := range objects {
		if environment, ok := object.(*environmentapi.Environment); ok {
			environments = append(environments, environment)
		} else {
			others = append(others, object)
		}
	}
	// A tracker without managed fields: the fake client's default one cannot convert KubeVirt's
	// uint64 fields.
	tracker := clienttesting.NewObjectTracker(scheme, serializer.NewCodecFactory(scheme).UniversalDecoder())
	c := fake.NewClientBuilder().WithScheme(scheme).WithObjectTracker(tracker).
		WithObjects(others...).
		WithInterceptorFuncs(interceptor.Funcs{Create: fakeCertManagerCreate}).Build()
	policy := policyservicetesting.New(t, credentialTestNamespace, peertls.SandboxControllerURI)
	identity := policy.CreateIdentityAndWait(t, defaultTestIdentity)
	for _, environment := range environments {
		recorded := environment.DeepCopy()
		recorded.Generation, recorded.ResourceVersion = 1, "1"
		if ref := recorded.Spec.Identity; ref != nil && ref.Name == identity.Name {
			ref.UID = identity.UID
		}
		recordstoretesting.Record(t, db, recorded)
		*environment = *recorded
	}
	r := &Reconciler{Ownership: Ownership{Holder: "first", Duration: 3 * time.Minute}, Claims: environmentclaims.Disabled(), Kube: NewKubernetesBackend(c, c, false, rows), Credentials: policy.WorkloadLifecycle(t), Identities: policy.View(), States: NewRuntimeStates(nil, time.Now), Now: time.Now, Rows: rows, Namespace: credentialTestNamespace, Templates: testTemplates{}}
	registerIdentities(t, r, policy, identity)
	return r, c
}

const credentialTestNamespace = "sandboxes"

func credentialTestEnvironment() *environmentapi.Environment {
	return &environmentapi.Environment{ObjectMeta: metav1.ObjectMeta{Namespace: credentialTestNamespace, Name: "test", UID: environmentUID}, Spec: environmentapi.EnvironmentSpec{Running: true, Identity: &environmentapi.IdentityRef{Name: defaultTestIdentity}}}
}

// readRecord is the Sandbox's registration in r's PolicyService.
func readRecord(t *testing.T, r *Reconciler, environment *environmentapi.Environment) registration.Registration {
	t.Helper()
	return policyOf(t, r).Workload(t, environment.Namespace, environment.Name)
}

// registered reports whether r's PolicyService holds a registration of the Sandbox key names.
func registered(t *testing.T, r *Reconciler, key client.ObjectKey) bool {
	t.Helper()
	_, err := policyOf(t, r).WorkloadRecords().Get(t.Context(), key.Namespace, key.Name)
	if err != nil && !errors.Is(err, registration.ErrNotFound) {
		t.Fatal(err)
	}
	return err == nil
}

func TestPodEnvironmentRuntimeTLSVolumeUsesCredentialSpecificSecret(t *testing.T) {
	t.Parallel()
	template := &recordstore.Template{Name: "environment-runtime"}
	podSpec := corev1.PodSpec{
		Containers: []corev1.Container{
			{Name: EnvironmentRuntimeContainer},
			{Name: "workload"},
		},
		InitContainers: []corev1.Container{{Name: EnvironmentRuntimeEgressSidecar}},
	}
	if blocked := withEnvironmentRuntimeTLS(template, &podSpec, runtimeCredentialTestSecret); blocked != nil {
		t.Fatalf("Environment Runtime TLS projection: %v", blocked)
	}
	volume := podSpec.Volumes[0]
	if volume.Name != EnvironmentRuntimeTLSVolumeName || volume.Projected == nil || volume.Projected.DefaultMode == nil || *volume.Projected.DefaultMode != 0440 {
		t.Fatalf("Environment Runtime TLS volume permissions/source = %#v", volume)
	}
	if got := volume.Projected.Sources[0].Secret.Name; got != runtimeCredentialTestSecret {
		t.Fatalf("Pod mounts Secret %q, want the issued credential's %q", got, runtimeCredentialTestSecret)
	}
	if got := volume.Projected.Sources[1].ConfigMap.Name; got != EnvironmentRuntimeTrustBundleName {
		t.Fatalf("Pod trusts ConfigMap %q, want %q", got, EnvironmentRuntimeTrustBundleName)
	}
	if got := volume.Projected.Sources[1].ConfigMap.Items[0].Path; got != "ca.crt" {
		t.Fatalf("trust bundle path = %q, want ca.crt", got)
	}
	// The Gateway's client SVID is verified against the workload CA alone, beside the cluster bundle.
	if got := volume.Projected.Sources[2].ConfigMap; got == nil || got.Name != EnvironmentRuntimeWorkloadTrustBundleName || len(got.Items) != 1 || got.Items[0].Path != EnvironmentRuntimeWorkloadTrustFile {
		t.Fatalf("workload trust projection = %#v, want %s as %s", got, EnvironmentRuntimeWorkloadTrustBundleName, EnvironmentRuntimeWorkloadTrustFile)
	}
	if len(podSpec.Containers[0].VolumeMounts) != 1 || podSpec.Containers[0].VolumeMounts[0].Name != volume.Name {
		t.Fatalf("runtime did not receive exactly the Environment Runtime TLS mount: %#v", podSpec.Containers[0].VolumeMounts)
	}
	if len(podSpec.InitContainers[0].VolumeMounts) != 1 || podSpec.InitContainers[0].VolumeMounts[0].Name != volume.Name {
		t.Fatalf("egress sidecar did not receive exactly the Environment Runtime TLS mount: %#v", podSpec.InitContainers[0].VolumeMounts)
	}
	if len(podSpec.Containers[1].VolumeMounts) != 0 {
		t.Fatalf("workload received the Environment Runtime TLS volume: %#v", podSpec.Containers[1].VolumeMounts)
	}
}

func TestPodEnvironmentRuntimeTLSWithoutEgressSidecarMountsOnlyRuntime(t *testing.T) {
	t.Parallel()
	template := &recordstore.Template{Name: "runtime-only"}
	podSpec := corev1.PodSpec{Containers: []corev1.Container{{Name: EnvironmentRuntimeContainer}, {Name: "workload"}}}
	if blocked := withEnvironmentRuntimeTLS(template, &podSpec, runtimeCredentialTestSecret); blocked != nil {
		t.Fatalf("runtime-only template was rejected: %v", blocked)
	}
	if len(podSpec.Volumes) != 1 || podSpec.Volumes[0].Name != EnvironmentRuntimeTLSVolumeName {
		t.Fatalf("runtime TLS volume = %+v", podSpec.Volumes)
	}
	if len(podSpec.Containers[0].VolumeMounts) != 1 || podSpec.Containers[0].VolumeMounts[0].Name != EnvironmentRuntimeTLSVolumeName {
		t.Fatalf("Runtime TLS mounts = %+v", podSpec.Containers[0].VolumeMounts)
	}
	if len(podSpec.Containers[1].VolumeMounts) != 0 {
		t.Fatalf("workload received a TLS mount: %+v", podSpec.Containers[1].VolumeMounts)
	}
}

func TestPodEnvironmentRuntimeTLSRejectsOtherContainersClaimingReservedMount(t *testing.T) {
	t.Parallel()
	template := &recordstore.Template{Name: "environment-runtime"}
	cases := []struct {
		name          string
		container     corev1.Container
		initContainer bool
	}{
		{
			name: "workload mounts injected credential volume at another path",
			container: corev1.Container{Name: "workload", VolumeMounts: []corev1.VolumeMount{{
				Name: EnvironmentRuntimeTLSVolumeName, MountPath: "/stolen",
			}}},
		},
		{
			name: "init container claims reserved mount path",
			container: corev1.Container{Name: "setup", VolumeMounts: []corev1.VolumeMount{{
				Name: "template-volume", MountPath: EnvironmentRuntimeTLSMountPath,
			}}},
			initContainer: true,
		},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			podSpec := corev1.PodSpec{Containers: []corev1.Container{{Name: EnvironmentRuntimeContainer}}}
			if test.initContainer {
				podSpec.InitContainers = []corev1.Container{test.container}
			} else {
				podSpec.Containers = append(podSpec.Containers, test.container)
			}
			blocked := withEnvironmentRuntimeTLS(template, &podSpec, runtimeCredentialTestSecret)
			if blocked == nil || blocked.reason != "TemplateInvalid" {
				t.Fatalf("reserved Environment Runtime TLS mount was accepted: %v", blocked)
			}
			if len(podSpec.Volumes) != 0 || len(podSpec.Containers[0].VolumeMounts) != 0 {
				t.Fatalf("rejected template was mutated before validation: volumes=%v runtime mounts=%v", podSpec.Volumes, podSpec.Containers[0].VolumeMounts)
			}
		})
	}
}

// credentialTestVM is the Sandbox's VM, its template carrying credential id and acceptedVMI recorded
// as accepted for it.
func credentialTestVM(environment *environmentapi.Environment, id, acceptedVMI string, strategy kubevirtv1.VirtualMachineRunStrategy) *kubevirtv1.VirtualMachine {
	return &kubevirtv1.VirtualMachine{
		ObjectMeta: metav1.ObjectMeta{
			Namespace: environment.Namespace, Name: environment.Name, UID: "vm-uid",
			Annotations: map[string]string{environmentapi.EnvironmentRuntimeCredentialMetadataKey: id, runtimecredentials.VMIUIDAnnotation: acceptedVMI},
			OwnerReferences: []metav1.OwnerReference{{
				APIVersion: environmentapi.GroupVersion.String(), Kind: "Sandbox", Name: environment.Name, UID: environment.UID, Controller: new(true),
			}},
		},
		Spec: kubevirtv1.VirtualMachineSpec{RunStrategy: &strategy},
	}
}

func credentialTestVMI(environment *environmentapi.Environment, uid types.UID, id string) *kubevirtv1.VirtualMachineInstance {
	return &kubevirtv1.VirtualMachineInstance{ObjectMeta: metav1.ObjectMeta{
		Namespace: environment.Namespace, Name: environment.Name, UID: uid,
		Labels: map[string]string{environmentapi.EnvironmentRuntimeCredentialMetadataKey: id},
	}}
}

// acceptVMI has the record accept vmiUID, as an earlier run of the controller would have.
func acceptVMI(t *testing.T, r *Reconciler, environment *environmentapi.Environment, vmiUID types.UID) requester.Issued {
	t.Helper()
	requestIssued(t, r, environment, nil)
	issued := requestIssued(t, r, environment, registration.VMI{UID: vmiUID})
	if !issued.Accepted {
		t.Fatalf("the record did not accept VMI %s: %+v", vmiUID, issued)
	}
	return issued
}

func TestAcceptedVMRunnerCredentialPublishesIncarnation(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	environment := credentialTestEnvironment()
	r, c := newCredentialReconciler(t, environment)
	issued := acceptVMI(t, r, environment, "vmi-current")
	vm := credentialTestVM(environment, issued.ID, "vmi-current", kubevirtv1.RunStrategyAlways)
	vmi := credentialTestVMI(environment, "vmi-current", issued.ID)
	launcher := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Namespace: environment.Namespace, Name: "virt-launcher-test", UID: "launcher-current"},
		Spec:       corev1.PodSpec{NodeName: "test-node"},
	}
	for _, object := range []client.Object{vm, vmi} {
		if err := c.Create(ctx, object); err != nil {
			t.Fatal(err)
		}
	}
	w := workload{vm: vm, vmi: vmi, launcher: launcher}
	if _, pending, err := r.ensureRuntimeCredential(ctx, environment, w, true); err != nil || pending == nil {
		t.Fatalf("naming the launcher should wait for the issuer: pending=%v err=%v", pending, err)
	}
	issueCredential(t, r, client.ObjectKeyFromObject(environment))
	w, pending, err := r.ensureRuntimeCredential(ctx, environment, w, true)
	if err != nil || pending != nil {
		t.Fatalf("accepted VMI: pending=%v err=%v", pending, err)
	}
	if !w.runtimeIncarnationPublished || w.credential.ID != issued.ID {
		t.Fatalf("matching, issued VMI was not published: workload=%#v", w)
	}
	if pod := registration.CallerPod(readRecord(t, r, environment).Binding); pod == nil || pod.UID != launcher.UID || pod.Name != launcher.Name {
		t.Fatalf("the record names %+v as the caller's Pod, want the launcher", pod)
	}
}

// A VMI KubeVirt recreated from the accepted one's template is never accepted: the VM halts and the
// record unbinds, which revokes the credential the template carries and rotates the ID.
func TestUnexpectedVMReplacementRotatesCredentialAndHaltsVM(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	environment := credentialTestEnvironment()
	r, c := newCredentialReconciler(t, environment)
	issued := acceptVMI(t, r, environment, "vmi-old")
	vm := credentialTestVM(environment, issued.ID, "vmi-old", kubevirtv1.RunStrategyAlways)
	vmi := credentialTestVMI(environment, "vmi-new", issued.ID)
	for _, object := range []client.Object{vm, vmi} {
		if err := c.Create(ctx, object); err != nil {
			t.Fatal(err)
		}
	}
	requests, err := r.runtimeCredentialRequests(ctx, environment)
	if err != nil {
		t.Fatal(err)
	}
	outcome, err := requests.Decide(ctx, environment, runtimecredentials.Workload{VM: vm, VMI: vmi}, true, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := outcome.(runtimecredentials.RotateVMI); !ok {
		t.Fatalf("replacement decision = %T", outcome)
	}
	var unchanged kubevirtv1.VirtualMachine
	if err := c.Get(ctx, client.ObjectKeyFromObject(vm), &unchanged); err != nil {
		t.Fatal(err)
	}
	if !runtimecredentials.VMRunning(&unchanged) || unchanged.Annotations[runtimecredentials.VMIUIDAnnotation] != "vmi-old" {
		t.Fatal("decision mutated the VM before apply")
	}
	if readRecord(t, r, environment).Binding == nil {
		t.Fatal("decision unbound the credential before halting the VM")
	}
	w, pending, err := r.ensureRuntimeCredential(ctx, environment, workload{vm: vm, vmi: vmi}, true)
	if err != nil {
		t.Fatal(err)
	}
	if pending == nil || pending.reason != "RunnerCredentialMismatch" {
		t.Fatalf("unexpected VMI replacement must be fenced: %v", pending)
	}
	if w.runtimeIncarnationPublished {
		t.Fatal("unexpected replacement VMI must not be accepted or published")
	}
	var gotVM kubevirtv1.VirtualMachine
	if err := c.Get(ctx, client.ObjectKeyFromObject(vm), &gotVM); err != nil {
		t.Fatal(err)
	}
	if gotVM.Spec.RunStrategy == nil || *gotVM.Spec.RunStrategy != kubevirtv1.RunStrategyHalted {
		t.Fatalf("unexpected replacement VM was not halted: runStrategy=%v", gotVM.Spec.RunStrategy)
	}
	if gotVM.Annotations[runtimecredentials.VMIUIDAnnotation] != "" || gotVM.Annotations[runtimecredentials.LastVMIUIDAnnotation] != "vmi-old" {
		t.Fatalf("VM credential binding lost its accepted incarnation fence: %#v", gotVM.Annotations)
	}
	if record := readRecord(t, r, environment); record.Binding != nil {
		t.Fatalf("the record still binds %+v", record.Binding)
	}
	issueCredential(t, r, client.ObjectKeyFromObject(environment))
	if record := readRecord(t, r, environment); record.Status.CredentialID == issued.ID || record.Status.Accepted != nil {
		t.Fatalf("the replaced VMI's credential was not rotated: %+v", record.Status)
	}
}

// A stopped VM whose last VMI was accepted restarts only with a fresh credential, written into its
// template before it runs.
func TestFinalizerRotatesStoppedVMRunnerCredentialBeforeRestart(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	environment := credentialTestEnvironment()
	r, c := newCredentialReconciler(t, environment)
	old := acceptVMI(t, r, environment, "vmi-old")
	vm := credentialTestVM(environment, old.ID, "vmi-old", kubevirtv1.RunStrategyHalted)
	if err := c.Create(ctx, vm); err != nil {
		t.Fatal(err)
	}
	w, pending, err := r.ensureRuntimeCredential(ctx, environment, workload{vm: vm}, true)
	if err != nil || pending == nil {
		t.Fatalf("a fresh VM credential should gate restart while it is issued: pending=%v err=%v", pending, err)
	}
	if _, gate, err := r.converge(ctx, environment, w, true, pending); err != nil || gate == nil {
		t.Fatalf("converge discarded the pending credential gate: gate=%v err=%v", gate, err)
	}
	var gotVM kubevirtv1.VirtualMachine
	if err := c.Get(ctx, client.ObjectKeyFromObject(vm), &gotVM); err != nil {
		t.Fatal(err)
	}
	if gotVM.Spec.RunStrategy == nil || *gotVM.Spec.RunStrategy != kubevirtv1.RunStrategyHalted {
		t.Fatal("VM started while its replacement credential was pending")
	}

	issueCredential(t, r, client.ObjectKeyFromObject(environment))
	w, pending, err = r.ensureRuntimeCredential(ctx, environment, workload{vm: &gotVM}, true)
	if err != nil || pending != nil {
		t.Fatalf("issued VM credential: pending=%v err=%v", pending, err)
	}
	if err := c.Get(ctx, client.ObjectKeyFromObject(vm), &gotVM); err != nil {
		t.Fatal(err)
	}
	newID := gotVM.Annotations[environmentapi.EnvironmentRuntimeCredentialMetadataKey]
	if newID == old.ID || newID != w.credential.ID || !runtimecredentials.ValidID(newID) {
		t.Fatalf("restart did not rotate the old VMI's credential: %q, workload %q", newID, w.credential.ID)
	}
	if gotVM.Annotations[runtimecredentials.VMIUIDAnnotation] != "" || gotVM.Annotations[runtimecredentials.LastVMIUIDAnnotation] != "vmi-old" {
		t.Fatalf("stopped VM lost the prior VMI fence: %#v", gotVM.Annotations)
	}
	if w.runtimeIncarnationPublished {
		t.Fatalf("new VM identity was accepted before a VMI bound it: %#v", w)
	}
}

func TestDeletingVMRetainsOnlyPreviouslyPublishedLauncher(t *testing.T) {
	t.Parallel()
	deletionTimestamp := metav1.NewTime(testNow)
	for _, tc := range []struct {
		name       string
		launcherID string
		wantLive   bool
	}{
		{name: "current", launcherID: "launcher-current", wantLive: true},
		{name: "replacement", launcherID: "launcher-replacement", wantLive: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			launcher := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "virt-launcher-test", UID: types.UID(tc.launcherID)}}
			environment := credentialTestEnvironment()
			environment.Status.Incarnation = &environmentapi.Incarnation{Name: launcher.Name, UID: "launcher-current"}
			vm := credentialTestVM(environment, "0123456789abcdef0123456789abcdef", "", kubevirtv1.RunStrategyAlways)
			vm.DeletionTimestamp, vm.Finalizers = &deletionTimestamp, []string{"test.example/finalizer"}
			r, _ := newCredentialReconciler(t, environment, vm.DeepCopy())
			w, pending, err := r.ensureRuntimeCredential(context.Background(), environment, workload{vm: vm, launcher: launcher}, true)
			if err != nil || pending != nil {
				t.Fatalf("deleting VM should not wait on credential mutation: pending=%v err=%v", pending, err)
			}
			if w.runtimeIncarnationPublished != tc.wantLive {
				t.Fatalf("published replacement launcher = %v, want %v", w.runtimeIncarnationPublished, tc.wantLive)
			}
			if registered(t, r, client.ObjectKeyFromObject(environment)) {
				t.Fatal("a deleting VM requested a credential")
			}
		})
	}
}

func TestPodCredentialMismatchDoesNotPublishReplacementDuringFinalization(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	environment := credentialTestEnvironment()
	environment.Status.RunnerCredential = &environmentapi.RunnerCredential{Kind: environmentapi.RunnerCredentialKindPod, PodUID: "pod-old"}
	environment.Status.Incarnation = &environmentapi.Incarnation{Name: environment.Name, UID: "pod-old"}
	pod := runtimeCredentialTestPod("pod-replacement", "0123456789abcdef0123456789abcdef")
	r, c := newCredentialReconciler(t, environment, pod)
	w, pending, err := r.ensureRuntimeCredential(ctx, environment, workload{pod: pod}, true)
	if err != nil || pending == nil || pending.reason != "RunnerCredentialMismatch" {
		t.Fatalf("replacement Pod should remain fenced: pending=%v err=%v", pending, err)
	}
	if w.runtimeIncarnationPublished {
		t.Fatal("replacement Pod inherited the prior Pod UID's published route")
	}
	if err := c.Get(ctx, client.ObjectKeyFromObject(pod), &corev1.Pod{}); !apierrors.IsNotFound(err) {
		t.Fatalf("stale replacement Pod was not deleted: %v", err)
	}
}

// A Pod started with a credential the record no longer issues is replaced, never accepted.
func TestPodWithARotatedCredentialIsReplaced(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	environment := credentialTestEnvironment()
	r, c := newCredentialReconciler(t, environment)
	started := requestIssued(t, r, environment, nil)
	first := runtimeCredentialTestPod("pod-first", started.ID)
	if err := c.Create(ctx, first); err != nil {
		t.Fatal(err)
	}
	w, pending, err := r.ensureRuntimeCredential(ctx, getEnvironmentObject(t, r, environment), workload{pod: first}, true)
	if err == nil && pending != nil {
		issueCredential(t, r, client.ObjectKeyFromObject(environment))
		w, pending, err = r.ensureRuntimeCredential(ctx, getEnvironmentObject(t, r, environment), workload{pod: first}, true)
	}
	if err != nil || pending != nil || !w.runtimeIncarnationPublished || w.credential.ID != started.ID {
		t.Fatalf("the first Pod was not accepted with the ID it started with: %+v, pending=%v err=%v", w, pending, err)
	}
	if _, err := r.updateStatus(ctx, getEnvironmentObject(t, r, environment), w, nil, nil); err != nil {
		t.Fatal(err)
	}
	if bound := getRuntimeCredential(t, r, environment); bound.PodUID != "pod-first" {
		t.Fatalf("Sandbox accepted %+v", bound)
	}

	// The first Pod is gone; a stale replacement still carries its ID.
	if err := c.Delete(ctx, first); err != nil {
		t.Fatal(err)
	}
	if _, _, err := r.ensureRuntimeCredential(ctx, getEnvironmentObject(t, r, environment), workload{}, true); err != nil {
		t.Fatal(err)
	}
	issueCredential(t, r, client.ObjectKeyFromObject(environment))
	stale := runtimeCredentialTestPod("pod-stale", started.ID)
	if err := c.Create(ctx, stale); err != nil {
		t.Fatal(err)
	}
	if _, pending, err := r.ensureRuntimeCredential(ctx, getEnvironmentObject(t, r, environment), workload{pod: stale}, true); err != nil || pending == nil || pending.reason != "RunnerCredentialMismatch" {
		t.Fatalf("a Pod with the revoked ID was not fenced: pending=%v err=%v", pending, err)
	}
	if err := c.Get(ctx, client.ObjectKeyFromObject(stale), &corev1.Pod{}); !apierrors.IsNotFound(err) {
		t.Fatalf("the stale Pod was not deleted: %v", err)
	}
}

func runtimeCredentialTestPod(uid types.UID, id string) *corev1.Pod {
	return &corev1.Pod{ObjectMeta: metav1.ObjectMeta{
		Namespace: credentialTestNamespace, Name: "test", UID: uid,
		Labels: map[string]string{environmentapi.EnvironmentRuntimeCredentialMetadataKey: id},
	}}
}

func getEnvironmentObject(t *testing.T, r *Reconciler, environment *environmentapi.Environment) *environmentapi.Environment {
	t.Helper()
	current, err := r.Rows.Get(context.Background(), client.ObjectKeyFromObject(environment))
	if err != nil {
		t.Fatal(err)
	}
	return current
}

func getRuntimeCredential(t *testing.T, r *Reconciler, environment *environmentapi.Environment) environmentapi.RunnerCredential {
	t.Helper()
	return runtimecredentials.Binding(getEnvironmentObject(t, r, environment))
}

func TestStatusBindingIgnoresRunnerCredentialAnnotations(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	// A Sandbox writer holding patch but not sandboxes/status sets the VM credential annotations on
	// the Sandbox, pointing at another generation.
	environment := credentialTestEnvironment()
	environment.Annotations = map[string]string{
		environmentapi.EnvironmentRuntimeCredentialMetadataKey: "fedcba9876543210fedcba9876543210",
		runtimecredentials.LastVMIUIDAnnotation:                "vmi-other",
	}
	r, c := newCredentialReconciler(t, environment)
	issued := requestIssued(t, r, environment, nil)
	pod := runtimeCredentialTestPod("pod-current", issued.ID)
	if err := c.Create(ctx, pod); err != nil {
		t.Fatal(err)
	}
	requestIssued(t, r, environment, registration.Pod{Name: pod.Name, UID: pod.UID})
	current := getEnvironmentObject(t, r, environment)
	current.Status.RunnerCredential = &environmentapi.RunnerCredential{Kind: environmentapi.RunnerCredentialKindPod, PodUID: "pod-current"}
	if err := r.Rows.WriteStatus(ctx, current); err != nil {
		t.Fatal(err)
	}
	w, pending, err := r.ensureRuntimeCredential(ctx, current, workload{pod: pod}, true)
	if err != nil || pending != nil || !w.runtimeIncarnationPublished {
		t.Fatalf("annotations unbound the Environment Runtime credential: pending=%v err=%v", pending, err)
	}
	if got := getRuntimeCredential(t, r, environment); got != *current.Status.RunnerCredential {
		t.Fatalf("status binding changed to %#v", got)
	}
}

func TestVMChildWriteSurvivesFailedCredentialStatusWrite(t *testing.T) {
	t.Parallel()
	for _, restart := range []bool{false, true} {
		name := "accept-vmi"
		if restart {
			name = "restart-vm"
		}
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			r, c := newReconciler(t, true, testVMTemplate("test-guest:v1"))
			reconcileOnce(t, r)
			environment := getEnvironment(t, r)
			vmi, launcher := startVMI(t, c, kubevirtv1.Running)
			issued := requestIssued(t, r, environment, registration.VMI{UID: vmi.UID, Launcher: &registration.Pod{Name: launcher.Name, UID: launcher.UID}})
			if restart {
				reconcileOnce(t, r)
				if err := c.Delete(ctx, launcher); err != nil {
					t.Fatal(err)
				}
				if err := c.Delete(ctx, vmi); err != nil {
					t.Fatal(err)
				}
				if err := r.Kube.haltVM(ctx, getVM(t, c)); err != nil {
					t.Fatal(err)
				}
				// Simulate status lagging acceptance as well as the following restart.
				environment = getEnvironment(t, r)
				environment.Status.RunnerCredential = nil
				if err := r.Rows.WriteStatus(ctx, environment); err != nil {
					t.Fatal(err)
				}
				requests, err := r.runtimeCredentialRequests(ctx, environment)
				if err != nil {
					t.Fatal(err)
				}
				if _, _, err := requests.RequestStart(ctx, environment); err != nil {
					t.Fatal(err)
				}
				issueCredential(t, r, environmentKey)
			}
			allow := refuseRecordWrites(t, r, fmt.Sprintf(`EXISTS (SELECT FROM environment_runner_credential WHERE environment_uid=NEW.environment_uid AND last_vmi_uid='%s')`, vmi.UID))
			if _, err := r.Reconcile(ctx, request); !recordstoretesting.Refused(err) {
				t.Fatalf("status update = %v, want the refusal", err)
			}
			vm := getVM(t, c)
			if vm.Annotations[runtimecredentials.LastVMIUIDAnnotation] != string(vmi.UID) {
				t.Fatalf("VM lost accepted VMI: %v", vm.Annotations)
			}
			activeID := vm.Annotations[environmentapi.EnvironmentRuntimeCredentialMetadataKey]
			if restart {
				if !runtimecredentials.VMRunning(vm) || activeID == issued.ID || vm.Annotations[runtimecredentials.VMIUIDAnnotation] != "" {
					t.Fatalf("restart child write did not survive: %#v", vm)
				}
			} else if vm.Annotations[runtimecredentials.VMIUIDAnnotation] != string(vmi.UID) {
				t.Fatalf("VMI acceptance did not survive: %v", vm.Annotations)
			}
			allow()
			// Fresh API objects and a new Reconciler model a leader restart after the failed write.
			recovered := &Reconciler{Ownership: r.Ownership, Claims: environmentclaims.Disabled(), Kube: NewKubernetesBackend(c, c, true, r.Rows), Credentials: r.Credentials, Identities: r.Identities, States: NewRuntimeStates(nil, time.Now), Now: time.Now, Rows: r.Rows, Namespace: r.Namespace, Templates: r.Templates}
			if _, err := recovered.Reconcile(ctx, request); err != nil {
				t.Fatal(err)
			}
			bound := getEnvironment(t, r).Status.RunnerCredential
			if bound == nil || bound.Kind != environmentapi.RunnerCredentialKindVM || bound.LastVMIUID != string(vmi.UID) || bound.PodUID != "" {
				t.Fatalf("recovered binding = %+v", bound)
			}
			if got := getVM(t, c).Annotations[environmentapi.EnvironmentRuntimeCredentialMetadataKey]; got != activeID {
				t.Fatalf("recovery rotated credential %s to %s", activeID, got)
			}
			if !restart {
				incarnation := getEnvironment(t, r).Status.Incarnation
				if incarnation == nil || incarnation.UID != string(launcher.UID) {
					t.Fatalf("recovered incarnation = %+v", incarnation)
				}
			}
		})
	}
}
