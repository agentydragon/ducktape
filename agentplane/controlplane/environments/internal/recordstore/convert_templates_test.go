package recordstore

import (
	"strings"
	"testing"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/environmentapi"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/templatespec"
	volumepb "github.com/agentydragon/ducktape/agentplane/proto/volumepb"
	"github.com/google/uuid"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/equality"
	"k8s.io/apimachinery/pkg/api/resource"
	kubevirtv1 "kubevirt.io/api/core/v1"
)

func executorResources(memoryLimit string) corev1.ResourceRequirements {
	return corev1.ResourceRequirements{
		Requests: corev1.ResourceList{
			corev1.ResourceCPU: resource.MustParse("250m"), corev1.ResourceMemory: resource.MustParse("1Gi"),
			corev1.ResourceEphemeralStorage: resource.MustParse("2Gi"),
		},
		Limits: corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("2"), corev1.ResourceMemory: resource.MustParse(memoryLimit)},
	}
}

func podTemplate(memoryLimit string) *templatespec.EnvironmentTemplateSpec {
	spec := templateSpec("state")
	spec.Pod.Spec.Containers = []corev1.Container{
		{Name: "environment-runtime"}, {
			Name: "codex-executor", Resources: executorResources(memoryLimit),
			VolumeMounts: []corev1.VolumeMount{{Name: "workspace", MountPath: "/workspace"}},
		},
	}
	spec.WorkspaceVolume = &templatespec.WorkspaceVolume{Name: "workspace", Layout: templatespec.VolumeLayout{Type: templatespec.DirectoryTree}}
	return spec
}

func vmTemplate() *templatespec.EnvironmentTemplateSpec {
	spec := templateSpec("state")
	instance := &kubevirtv1.VirtualMachineInstanceTemplateSpec{}
	instance.Spec.Domain.Devices.Disks = []kubevirtv1.Disk{{Name: "workspace", DiskDevice: kubevirtv1.DiskDevice{Disk: &kubevirtv1.DiskTarget{}}}}
	spec.Pod, spec.VM = nil, &kubevirtv1.VirtualMachineSpec{Template: instance}
	block := corev1.PersistentVolumeBlock
	spec.WorkspaceVolume = &templatespec.WorkspaceVolume{
		Name: "workspace", Layout: templatespec.VolumeLayout{Type: templatespec.BlockFilesystem, Filesystem: "ext4"},
		Claim: corev1.PersistentVolumeClaimSpec{VolumeMode: &block},
	}
	return spec
}

// createFromTemplate records an Environment on a template of its own name, with a Volume in each slot when attached.
func createFromTemplate(t *testing.T, store *Store, name string, spec *templatespec.EnvironmentTemplateSpec, attached bool) *environmentapi.Environment {
	t.Helper()
	ctx := t.Context()
	if _, err := store.CreateTemplate(ctx, name, spec, nil); err != nil {
		t.Fatal(err)
	}
	environment := testEnvironment(name, "", name, "")
	if err := store.Create(ctx, environment); err != nil {
		t.Fatal(err)
	}
	if attached {
		volume := func(purpose volumepb.VolumePurpose, layout templatespec.VolumeLayout) string {
			uid := uuid.New()
			if _, err := store.CreateVolume(ctx, Volume{
				UID: uid, Purpose: purpose, Layout: layout, Kubernetes: KubernetesVolume{StorageClass: "fast"}, CapacityBytes: 1 << 30,
			}); err != nil {
				t.Fatal(err)
			}
			if err := store.PinClaim(ctx, uid, ClaimPin{Namespace: testNamespace, Name: uid.String(), UID: uid.String()}); err != nil {
				t.Fatal(err)
			}
			// The attachment view does not exist at schema 39.
			if _, err := store.db.ExecContext(ctx, "UPDATE environment_volume SET sandbox_uid=$1 WHERE uid=$2", environment.UID, uid); err != nil {
				t.Fatal(err)
			}
			return uid.String()
		}
		environment.Spec.HarnessStoreUID = volume(volumepb.VolumePurpose_VOLUME_PURPOSE_HARNESS_STORE, spec.StateVolume.Layout)
		environment.Spec.WorkspaceVolumeUID = volume(volumepb.VolumePurpose_VOLUME_PURPOSE_WORKSPACE, spec.WorkspaceVolume.Layout)
		environment.Spec.ScopeRuntimeState = true
		state, workspace := environment.Spec.HarnessStoreUID, environment.Spec.WorkspaceVolumeUID
		environment.Status.Volumes = &environmentapi.EnvironmentVolumes{
			State:     &environmentapi.StateBinding{Name: state, UID: state, Layout: spec.StateVolume.Layout},
			Workspace: &environmentapi.WorkspaceBinding{Name: workspace, UID: workspace, Layout: spec.WorkspaceVolume.Layout},
		}
		tx, err := store.db.BeginTx(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = tx.Rollback() }()
		if err := ReplaceFields(ctx, tx, environment); err != nil {
			t.Fatal(err)
		}
		if err := tx.Commit(); err != nil {
			t.Fatal(err)
		}
	}
	return environment
}

func TestTemplateEnvironmentsGetTheSpecThatStartsTheSameWorkload(t *testing.T) {
	store := storeAtVersion(t, 39)
	pod := createFromTemplate(t, store, "pod", podTemplate("8Gi"), true)
	vm := createFromTemplate(t, store, "vm", vmTemplate(), true)
	// Without Volumes it fits no spec, but it will never start again.
	deleting := createFromTemplate(t, store, "deleting", podTemplate("8Gi"), false)
	if err := store.RequestDeletion(t.Context(), deleting); err != nil {
		t.Fatal(err)
	}

	if err := Up(t.Context(), store.db); err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		before *environmentapi.Environment
		want   environmentapi.Backend
	}{
		{pod, environmentapi.Backend{KubernetesPod: &environmentapi.KubernetesPod{Resources: executorResources("8Gi")}}},
		{vm, environmentapi.Backend{KubernetesVM: &environmentapi.KubernetesVM{}}},
	} {
		got := get(t, store, test.before)
		if got.Revision == test.before.Revision {
			t.Errorf("%s: a writer that read the old record could still write it", got.Name)
		}
		want := test.before.DeepCopy()
		want.Revision, want.Spec.Backend = got.Revision, &test.want
		if !equality.Semantic.DeepEqual(got, want) {
			t.Errorf("converted %+v, want %+v", got, want)
		}
		// Later writes keep the spec.
		got.Spec.Running = false
		if err := store.WriteSpec(t.Context(), got); err != nil {
			t.Fatal(err)
		}
	}
	if got := get(t, store, deleting); got.Spec.Backend != nil {
		t.Errorf("deleting Environment converted to %+v", got.Spec.Backend)
	}
}

func TestConversionRefusesAnEnvironmentNoSpecMatches(t *testing.T) {
	for name, test := range map[string]struct {
		template *templatespec.EnvironmentTemplateSpec
		attached bool
	}{
		"other-sizes": {podTemplate("16Gi"), true},
		"no-volumes":  {podTemplate("8Gi"), false},
	} {
		t.Run(name, func(t *testing.T) {
			store := storeAtVersion(t, 39)
			fits := createFromTemplate(t, store, "fits", podTemplate("8Gi"), true)
			createFromTemplate(t, store, name, test.template, test.attached)
			// The operator needs the name to investigate.
			if err := Up(t.Context(), store.db); err == nil || !strings.Contains(err.Error(), name) {
				t.Fatalf("conversion = %v, want a refusal naming %s", err, name)
			}
			if got := get(t, store, fits); got.Spec.Backend != nil {
				t.Fatal("a refused conversion changed another Environment")
			}
		})
	}
}
