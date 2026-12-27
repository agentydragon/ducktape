package sandboxcontroller

import (
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/client/reference"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/environmentclaims"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/recordstore"
	recordstoretesting "github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/recordstore/testing"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/templatespec"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/testing/testscheme"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/environmentapi"
	"github.com/agentydragon/ducktape/agentplane/identity/credentials/issuer"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	policyservicetesting "github.com/agentydragon/ducktape/agentplane/policy/testing/policyservice"
	"github.com/agentydragon/ducktape/agentplane/testing/eventually"
	"github.com/agentydragon/ducktape/agentplane/testing/kubeapiserver"
	"github.com/go-logr/logr"
	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/discovery"
	"k8s.io/client-go/rest"
	kubevirtv1 "kubevirt.io/api/core/v1"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/cache"
	"sigs.k8s.io/controller-runtime/pkg/client"
	ctrlconfig "sigs.k8s.io/controller-runtime/pkg/config"
	"sigs.k8s.io/controller-runtime/pkg/envtest"
	metricsserver "sigs.k8s.io/controller-runtime/pkg/metrics/server"
)

func withCertificateCRD(t *testing.T) kubeapiserver.Option {
	t.Helper()
	directory := t.TempDir()
	manifest := `apiVersion: apiextensions.k8s.io/v1
kind: CustomResourceDefinition
metadata:
  name: certificates.cert-manager.io
spec:
  group: cert-manager.io
  names:
    plural: certificates
    singular: certificate
    kind: Certificate
    listKind: CertificateList
  scope: Namespaced
  versions:
    - name: v1
      served: true
      storage: true
      schema:
        openAPIV3Schema:
          type: object
          x-kubernetes-preserve-unknown-fields: true
          properties:
            spec:
              type: object
              x-kubernetes-preserve-unknown-fields: true
            status:
              type: object
              x-kubernetes-preserve-unknown-fields: true
      subresources:
        status: {}
`
	if err := os.WriteFile(filepath.Join(directory, "certificate.yaml"), []byte(manifest), 0o600); err != nil {
		t.Fatal(err)
	}
	return func(environment *envtest.Environment) {
		environment.CRDDirectoryPaths = append(environment.CRDDirectoryPaths, directory)
	}
}

func runFakeCertificateSigner(ctx context.Context, objects client.Client, namespace string) error {
	ticker := time.NewTicker(20 * time.Millisecond)
	defer ticker.Stop()
	for {
		certificates := &unstructured.UnstructuredList{}
		certificates.SetGroupVersionKind(issuer.NewCertificate().GroupVersionKind().GroupVersion().WithKind("CertificateList"))
		if err := objects.List(ctx, certificates, client.InNamespace(namespace)); err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return err
		}
		for i := range certificates.Items {
			certificate := &certificates.Items[i]
			if conditions, _, _ := unstructured.NestedSlice(certificate.Object, "status", "conditions"); len(conditions) == 0 {
				certificate.Object["status"] = map[string]interface{}{"conditions": []interface{}{map[string]interface{}{
					"type": "Ready", "status": "True",
				}}}
				if err := objects.Status().Update(ctx, certificate); err != nil && !apierrors.IsConflict(err) {
					if ctx.Err() != nil {
						return nil
					}
					return err
				}
			}
			// cert-manager copies the Secret's labels from the Certificate's secretTemplate.
			labels, _, err := unstructured.NestedStringMap(certificate.Object, "spec", "secretTemplate", "labels")
			if err != nil {
				return err
			}
			secret := &corev1.Secret{
				ObjectMeta: metav1.ObjectMeta{
					Namespace: certificate.GetNamespace(), Name: certificate.GetName(), Labels: labels,
					Annotations: map[string]string{"cert-manager.io/certificate-name": certificate.GetName()},
				},
				Type: corev1.SecretTypeTLS,
				Data: map[string][]byte{"tls.crt": []byte("test-cert"), "tls.key": []byte("test-key")},
			}
			if err := objects.Create(ctx, secret); err != nil && !apierrors.IsAlreadyExists(err) {
				if ctx.Err() != nil {
					return nil
				}
				return err
			}
		}
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
		}
	}
}

func TestMain(m *testing.M) {
	os.Exit(recordstoretesting.RunTests(func() int { return policyservicetesting.RunTests(m.Run) }))
}

func TestManagerCacheSyncNeedsOnlyGrantedEnvironmentWatchKinds(t *testing.T) {
	const ns = "sandbox-controller-watch-contract"
	kube := kubeapiserver.StartForTest(t, kubeapiserver.WithAPIServerFlag("authorization-mode", "RBAC"))
	ctx := context.Background()
	if _, err := kube.Clientset.CoreV1().Namespaces().Create(ctx, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: ns}}, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	// The serving controller watches only Sandboxes' labelled children and Pod Events: it keeps Sandboxes in rows and
	// registers their workloads through PolicyService.
	if _, err := kube.Clientset.RbacV1().Roles(ns).Create(ctx, &rbacv1.Role{
		ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: "sandbox-controller"},
		Rules: []rbacv1.PolicyRule{
			{APIGroups: []string{""}, Resources: []string{"pods", "persistentvolumeclaims", "configmaps", "events"}, Verbs: []string{"get", "list", "watch"}},
		},
	}, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	if _, err := kube.Clientset.RbacV1().RoleBindings(ns).Create(ctx, &rbacv1.RoleBinding{
		ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: "sandbox-controller"},
		RoleRef:    rbacv1.RoleRef{APIGroup: rbacv1.GroupName, Kind: "Role", Name: "sandbox-controller"},
		Subjects:   []rbacv1.Subject{{Kind: rbacv1.UserKind, APIGroup: rbacv1.GroupName, Name: kubeapiserver.User}},
	}, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	controllerConfig := rest.CopyConfig(kube.Config)
	controllerConfig.BearerToken = kube.UserToken
	controllerConfig.BearerTokenFile = ""
	controllerConfig.Username, controllerConfig.Password = "", ""
	controllerConfig.TLSClientConfig.CertFile, controllerConfig.TLSClientConfig.KeyFile = "", ""
	controllerConfig.TLSClientConfig.CertData, controllerConfig.TLSClientConfig.KeyData = nil, nil
	scheme := testscheme.New(t)
	byObject, err := CacheByObject(false)
	if err != nil {
		t.Fatal(err)
	}
	mgr, err := ctrl.NewManager(controllerConfig, ctrl.Options{
		Scheme: scheme, Metrics: metricsserver.Options{BindAddress: "0"}, HealthProbeBindAddress: "0",
		// Both tests create the Sandbox controller in the same process.
		Controller: ctrlconfig.Controller{SkipNameValidation: new(true)},
		Cache:      cache.Options{DefaultNamespaces: map[string]cache.Config{ns: {}}, ByObject: byObject},
	})
	if err != nil {
		t.Fatal(err)
	}
	rows, _ := recordstoretesting.Listening(t)
	r := &Reconciler{
		Ownership: Ownership{Holder: "first", Duration: 3 * time.Minute},
		Claims:    environmentclaims.Disabled(),
		Kube:      NewKubernetesBackend(mgr.GetClient(), mgr.GetAPIReader(), false, rows), Identities: policyservicetesting.New(t, ns, peertls.SandboxControllerURI).View(),
		States: NewRuntimeStates(nil, time.Now), Now: time.Now, Rows: rows, Namespace: ns, Templates: testTemplates{},
	}
	if err := r.SetupWithManager(mgr); err != nil {
		t.Fatal(err)
	}
	startCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	started := make(chan error, 1)
	go func() { started <- mgr.Start(startCtx) }()
	if !mgr.GetCache().WaitForCacheSync(startCtx) {
		cancel()
		if err := <-started; err != nil {
			t.Fatalf("manager failed before its watch cache synced: %v", err)
		}
		t.Fatal("manager watch cache did not sync with the granted resource permissions")
	}
	cancel()
	if err := <-started; err != nil {
		t.Fatal(err)
	}
}

// controllerFixture is a running Sandbox Controller on a real API server without KubeVirt, with an Identity view, a
// credential issuer, a certificate signer and one Pod template in its namespace.
type controllerFixture struct {
	ctx        context.Context
	mgr        ctrl.Manager
	reconciler *Reconciler
	// objects reaches the API server.
	objects client.Client
	policy  *policyservicetesting.Fixture
	// rows holds the Sandbox records and template, the one the tests' Sandboxes start from.
	rows     *recordstore.Store
	template recordstore.Template
}

// startController runs the controller on ns.
func startController(t *testing.T, ns string) controllerFixture {
	t.Helper()
	ctrl.SetLogger(logr.FromSlogHandler(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelDebug})))
	kube := kubeapiserver.StartForTest(t, withCertificateCRD(t))
	config := kube.Config
	discoveryClient, err := discovery.NewDiscoveryClientForConfig(config)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := discoveryClient.ServerResourcesForGroupVersion(kubevirtv1.GroupVersion.String()); !apierrors.IsNotFound(err) {
		t.Fatalf("envtest unexpectedly serves KubeVirt: %v", err)
	}
	scheme := testscheme.New(t)
	byObject, err := CacheByObject(false)
	if err != nil {
		t.Fatal(err)
	}
	mgr, err := ctrl.NewManager(config, ctrl.Options{
		Scheme: scheme, Metrics: metricsserver.Options{BindAddress: "0"},
		Cache: cache.Options{DefaultNamespaces: map[string]cache.Config{ns: {}}, ByObject: byObject},
		// Each test in this binary starts a controller of the same name.
		Controller: ctrlconfig.Controller{SkipNameValidation: new(true)},
	})
	if err != nil {
		t.Fatal(err)
	}
	objects, err := client.New(config, client.Options{Scheme: scheme})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	policy := policyservicetesting.New(t, ns, peertls.SandboxControllerURI)
	rows, _ := recordstoretesting.Listening(t)
	claim := corev1.PersistentVolumeClaimSpec{
		AccessModes: []corev1.PersistentVolumeAccessMode{corev1.ReadWriteOnce},
		Resources:   corev1.VolumeResourceRequirements{Requests: corev1.ResourceList{corev1.ResourceStorage: resource.MustParse("1Gi")}},
	}
	template, err := rows.CreateTemplate(ctx, "environment-runtime", &templatespec.EnvironmentTemplateSpec{
		Pod:           &corev1.PodTemplateSpec{Spec: corev1.PodSpec{Containers: []corev1.Container{{Name: EnvironmentRuntimeContainer, Image: "example.invalid/runner:v1"}}}},
		StateVolume:   templatespec.StateVolume{Name: "state", Layout: templatespec.VolumeLayout{Type: templatespec.DirectoryTree}, Claim: claim},
		RuntimeVolume: &templatespec.StateVolume{Name: "runtime", Layout: templatespec.VolumeLayout{Type: templatespec.DirectoryTree}, Claim: claim},
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	r := &Reconciler{
		Ownership:      Ownership{Holder: "first", Duration: 3 * time.Minute},
		Claims:         environmentclaims.Disabled(),
		Kube:           NewKubernetesBackend(mgr.GetClient(), mgr.GetAPIReader(), false, rows),
		RepairInterval: 2 * time.Second,
		Quiescer:       noSessions{},
		Identities:     policy.View(),
		States:         NewRuntimeStates(nil, time.Now), Now: time.Now,
		Rows: rows, Namespace: ns, Templates: rows,
	}
	r.Credentials = policy.WorkloadLifecycle(t)
	if err := r.SetupWithManager(mgr); err != nil {
		t.Fatal(err)
	}
	// The Policy Controller's provisioner, which issues the credentials the Sandbox Controller registers.
	if err := mgr.Add(policy.WorkloadProvisioner(t, mgr.GetClient(), mgr.GetAPIReader(), ns)); err != nil {
		t.Fatal(err)
	}
	if err := objects.Create(ctx, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: ns}}); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- mgr.Start(ctx) }()
	t.Cleanup(func() {
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
	})
	signerDone := make(chan error, 1)
	go func() { signerDone <- runFakeCertificateSigner(ctx, objects, ns) }()
	t.Cleanup(func() {
		cancel()
		if err := <-signerDone; err != nil {
			t.Error(err)
		}
	})
	return controllerFixture{ctx: ctx, mgr: mgr, reconciler: r, objects: objects, policy: policy, rows: rows, template: template}
}

// Exercise a real API server without KubeVirt and real SSA field ownership and manager watches.
func TestChildApplyOwnershipAndDriftWithoutKubeVirt(t *testing.T) {
	const ns = "child-ssa"
	f := startController(t, ns)
	ctx, mgr, r, objects, policy, rows, template := f.ctx, f.mgr, f.reconciler, f.objects, f.policy, f.rows, f.template
	key := types.NamespacedName{Namespace: ns, Name: "sandbox"}
	// The helper returns once the view holds the Identity, so the Sandbox below never waits on a change signal.
	agent := policy.CreateIdentityAndWait(t, "integration-agent")
	acting := &environmentapi.IdentityRef{Name: agent.Name, UID: agent.UID}
	environment := &environmentapi.Environment{ObjectMeta: metav1.ObjectMeta{Name: key.Name, Namespace: ns}, Spec: environmentapi.EnvironmentSpec{
		Template: template.Name, Running: true, Identity: acting,
	}}
	if err := rows.Create(ctx, environment); err != nil {
		t.Fatal(err)
	}
	var pod corev1.Pod
	eventually.Eventually(t, "the Sandbox to bind its Pod's credential", func() bool {
		current, err := rows.Get(ctx, key)
		if err != nil || objects.Get(ctx, key, &pod) != nil || current.Status.RunnerCredential == nil {
			return false
		}
		environment = current
		return current.Status.RunnerCredential.PodUID == string(pod.UID)
	})
	// The apiserver keeps both trust sources: the cluster bundle and the workload CA alone.
	tlsVolume := slices.IndexFunc(pod.Spec.Volumes, func(volume corev1.Volume) bool { return volume.Name == EnvironmentRuntimeTLSVolumeName })
	if tlsVolume < 0 || pod.Spec.Volumes[tlsVolume].Projected == nil || !slices.ContainsFunc(pod.Spec.Volumes[tlsVolume].Projected.Sources, func(source corev1.VolumeProjection) bool {
		return source.ConfigMap != nil && source.ConfigMap.Name == EnvironmentRuntimeWorkloadTrustBundleName && slices.Equal(source.ConfigMap.Items, []corev1.KeyToPath{{Key: EnvironmentRuntimeTrustBundleKey, Path: EnvironmentRuntimeWorkloadTrustFile}})
	}) {
		t.Fatalf("Environment Runtime Pod volumes = %#v, want the workload CA projected as %s", pod.Spec.Volumes, EnvironmentRuntimeWorkloadTrustFile)
	}
	var launch corev1.ConfigMap
	launchKey := types.NamespacedName{Namespace: ns, Name: LaunchConfigMapName(key.Name)}
	if err := objects.Get(ctx, launchKey, &launch); err != nil {
		t.Fatal(err)
	}
	wantLaunch := launch.BinaryData[LaunchFile]
	launch.BinaryData[LaunchFile] = []byte("wrong")
	launch.Data = map[string]string{"unrelated": "keep"}
	if err := objects.Update(ctx, &launch); err != nil {
		t.Fatal(err)
	}
	eventually.Eventually(t, "the launch ConfigMap to be repaired", func() bool {
		return objects.Get(ctx, launchKey, &launch) == nil && slices.Equal(launch.BinaryData[LaunchFile], wantLaunch) && launch.Data["unrelated"] == "keep"
	})
	version := launch.ResourceVersion
	if blocked, err := r.Kube.ensureLaunch(ctx, environment); blocked != nil || err != nil {
		t.Fatalf("unchanged launch apply: %v, %v", blocked, err)
	}
	if err := objects.Get(ctx, launchKey, &launch); err != nil || launch.ResourceVersion != version {
		t.Fatalf("unchanged apply wrote ConfigMap: version %s -> %s, error %v", version, launch.ResourceVersion, err)
	}
	deletedUID := launch.UID
	if err := objects.Delete(ctx, &launch); err != nil {
		t.Fatal(err)
	}
	eventually.Eventually(t, "the launch ConfigMap to be recreated", func() bool {
		return objects.Get(ctx, launchKey, &launch) == nil && launch.UID != deletedUID && slices.Equal(launch.BinaryData[LaunchFile], wantLaunch)
	})
	for _, test := range []struct {
		name, reason string
		foreign      client.Object
	}{
		{"foreign-launch", "ConfigMapConflict", &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: "foreign-launch-launch", Namespace: ns}}},
	} {
		t.Run(test.name, func(t *testing.T) {
			if err := objects.Create(ctx, test.foreign); err != nil {
				t.Fatal(err)
			}
			other := &environmentapi.Environment{ObjectMeta: metav1.ObjectMeta{Name: test.name, Namespace: ns}, Spec: environmentapi.EnvironmentSpec{Template: template.Name, Running: true, Identity: acting}}
			if err := rows.Create(ctx, other); err != nil {
				t.Fatal(err)
			}
			otherKey := client.ObjectKeyFromObject(other)
			eventually.Eventually(t, "the Running reason "+test.reason, func() bool { return runningReasonIs(ctx, rows, otherKey, test.reason) })
			if err := objects.Get(ctx, otherKey, &corev1.Pod{}); !apierrors.IsNotFound(err) {
				t.Fatalf("foreign child allowed a Pod: %v", err)
			}
			// No deletion event for an object outside the cache selector.
			if err := objects.Delete(ctx, test.foreign); err != nil {
				t.Fatal(err)
			}
			eventually.Eventually(t, "repair after unlabelled conflict clears", func() bool { return objects.Get(ctx, otherKey, &corev1.Pod{}) == nil })
		})
	}
	t.Run("template-change-enqueues-sandbox", func(t *testing.T) {
		spec := template.Spec.DeepCopy()
		spec.Pod.Spec.Containers[0].Name = "missing-runner"
		changed, err := rows.CreateTemplate(ctx, "repaired-template", spec, nil)
		if err != nil {
			t.Fatal(err)
		}
		other := &environmentapi.Environment{ObjectMeta: metav1.ObjectMeta{Name: "template-watch", Namespace: ns}, Spec: environmentapi.EnvironmentSpec{Template: changed.Name, Running: true, Identity: acting}}
		if err := rows.Create(ctx, other); err != nil {
			t.Fatal(err)
		}
		otherKey := client.ObjectKeyFromObject(other)
		eventually.Eventually(t, "the Running reason TemplateInvalid", func() bool { return runningReasonIs(ctx, rows, otherKey, "TemplateInvalid") })
		spec.Pod.Spec.Containers[0].Name = EnvironmentRuntimeContainer
		if _, err := rows.UpdateTemplate(ctx, changed.Name, changed.UID, spec); err != nil {
			t.Fatal(err)
		}
		eventually.Eventually(t, "the Pod of the repaired template", func() bool { return objects.Get(ctx, otherKey, &corev1.Pod{}) == nil })
	})
	t.Run("cache-holds-only-labeled-objects", func(t *testing.T) {
		for _, test := range []struct {
			kind      string
			unlabeled client.Object
			labeled   client.Object
		}{
			{
				"ConfigMap",
				&corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: "cache-unlabeled-configmap", Namespace: ns}},
				&corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: "cache-labeled-configmap", Namespace: ns, Labels: map[string]string{reference.SandboxLabel: "no-such-sandbox"}}},
			},
		} {
			t.Run(test.kind, func(t *testing.T) {
				// The unlabeled object is created first, so once the labeled one is cached the
				// informer has seen the earlier event too.
				if err := objects.Create(ctx, test.unlabeled); err != nil {
					t.Fatal(err)
				}
				if err := objects.Create(ctx, test.labeled); err != nil {
					t.Fatal(err)
				}
				eventually.Eventually(t, "the labeled "+test.kind+" to be cached", func() bool {
					return mgr.GetCache().Get(ctx, client.ObjectKeyFromObject(test.labeled), test.labeled.DeepCopyObject().(client.Object)) == nil
				})
				if err := mgr.GetCache().Get(ctx, client.ObjectKeyFromObject(test.unlabeled), test.unlabeled.DeepCopyObject().(client.Object)); !apierrors.IsNotFound(err) {
					t.Fatalf("cache holds the unlabeled %s: %v", test.kind, err)
				}
			})
		}
	})
	vmSpec := template.Spec.DeepCopy()
	vmSpec.Pod = nil
	vmSpec.VM = &kubevirtv1.VirtualMachineSpec{Template: &kubevirtv1.VirtualMachineInstanceTemplateSpec{}}
	vmTemplate, err := rows.CreateTemplate(ctx, "vm-runner", vmSpec, nil)
	if err != nil {
		t.Fatal(err)
	}
	vmEnvironment := &environmentapi.Environment{
		ObjectMeta: metav1.ObjectMeta{Name: "vm-without-api", Namespace: ns},
		Spec:       environmentapi.EnvironmentSpec{Template: vmTemplate.Name, Running: true, Identity: acting},
	}
	if err := rows.Create(ctx, vmEnvironment); err != nil {
		t.Fatal(err)
	}
	vmKey := client.ObjectKeyFromObject(vmEnvironment)
	eventually.Eventually(t, "the Running reason KubeVirtMissing", func() bool { return runningReasonIs(ctx, rows, vmKey, "KubeVirtMissing") })
}

// runningReasonIs reports whether the named Sandbox's row has a Running condition with reason.
func runningReasonIs(ctx context.Context, rows *recordstore.Store, key client.ObjectKey, reason string) bool {
	environment, err := rows.Get(ctx, key)
	if err != nil {
		return false
	}
	condition := meta.FindStatusCondition(environment.Status.Conditions, environmentapi.ConditionRunning)
	return condition != nil && condition.Reason == reason
}

// noSessions stands in for the Environment Runtime, which does not run here: with no Sessions to seal, every quiesce
// is final at once.
type noSessions struct{}

func (noSessions) Quiesce(context.Context, *environmentapi.Environment, *time.Time) (QuiesceResult, error) {
	return QuiesceResult{}, nil
}
