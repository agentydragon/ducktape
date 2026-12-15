package main

import (
	"encoding/json"
	"os"
	"testing"

	recordstoretesting "github.com/agentydragon/ducktape/agentplane/environments/internal/recordstore/testing"
	"github.com/agentydragon/ducktape/agentplane/environments/reference"
	"github.com/agentydragon/ducktape/agentplane/environments/templatespec"
	sandboxapi "github.com/agentydragon/ducktape/agentplane/sandboxes/api"
	"github.com/google/uuid"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

func TestMain(m *testing.M) { os.Exit(recordstoretesting.RunTests(m.Run)) }

func TestAdoptStaging(t *testing.T) {
	ctx := t.Context()
	store, db := recordstoretesting.Listening(t)
	layout := templatespec.VolumeLayout{Type: templatespec.DirectoryTree}
	tmpl, err := store.CreateTemplate(ctx, "pod", &templatespec.SandboxTemplateSpec{
		StateVolume:     templatespec.StateVolume{Name: "state", Layout: layout},
		WorkspaceVolume: &templatespec.WorkspaceVolume{Name: "workspace", Layout: layout},
		Pod:             &corev1.PodTemplateSpec{Spec: corev1.PodSpec{Containers: []corev1.Container{{Name: "runner", VolumeMounts: []corev1.VolumeMount{{Name: "workspace", MountPath: "/workspace"}}}}}},
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	sb := &sandboxapi.Sandbox{ObjectMeta: metav1.ObjectMeta{Name: "example", Namespace: namespace, UID: types.UID(uuid.NewString())}}
	sb.Spec.Template = tmpl.Name
	sb.Spec.TemplateUID = tmpl.UID.String()
	claim := func(slot, class, key string) *corev1.PersistentVolumeClaim {
		data, err := json.Marshal(map[string]any{"layout": layout})
		if err != nil {
			t.Fatal(err)
		}
		return &corev1.PersistentVolumeClaim{
			ObjectMeta: metav1.ObjectMeta{
				Name: sb.Name + "-" + slot, Namespace: namespace, UID: types.UID(uuid.NewString()),
				Labels:      map[string]string{reference.SandboxUIDLabel: string(sb.UID), reference.SandboxLabel: sb.Name},
				Annotations: map[string]string{"agentplane.allegedly.works/" + key: string(data)},
			},
			Spec:   corev1.PersistentVolumeClaimSpec{VolumeName: "pv-" + slot, StorageClassName: &class, AccessModes: []corev1.PersistentVolumeAccessMode{corev1.ReadWriteOnce}, Resources: corev1.VolumeResourceRequirements{Requests: corev1.ResourceList{corev1.ResourceStorage: resource.MustParse("10Gi")}}},
			Status: corev1.PersistentVolumeClaimStatus{Phase: corev1.ClaimBound},
		}
	}
	state := claim("state", "ssd", "state-volume-record")
	workspace := claim("workspace", "hdd", "workspace-record")
	sb.Status.Volumes = &sandboxapi.SandboxVolumes{
		State:     &sandboxapi.StateBinding{Name: state.Name, UID: string(state.UID), Layout: layout},
		Workspace: &sandboxapi.WorkspaceBinding{Name: workspace.Name, UID: string(workspace.UID), Layout: layout},
	}
	recordstoretesting.Record(t, db, sb)
	objects := fake.NewClientBuilder().WithObjects(state, workspace).Build()
	plan, digest, err := adopt(ctx, db, objects, sb.Name, "")
	if err != nil {
		t.Fatal(err)
	}
	unchanged := func() {
		t.Helper()
		ids, err := store.VolumeIDs(ctx, uuid.Nil, 10)
		if err != nil || len(ids) != 0 {
			t.Fatalf("unexpected Volumes: %v %v", ids, err)
		}
		got, err := store.Get(ctx, client.ObjectKeyFromObject(sb))
		if err != nil || got.ResourceVersion != sb.ResourceVersion {
			t.Fatalf("changed record: %v %v", got, err)
		}
	}
	unchanged()
	replacement := workspace.DeepCopy()
	replacement.UID = types.UID(uuid.NewString())
	if _, _, err := adopt(ctx, db, fake.NewClientBuilder().WithObjects(state, replacement).Build(), sb.Name, digest); err == nil {
		t.Fatal("accepted replacement")
	}
	if _, _, err := adopt(ctx, db, objects, sb.Name, "stale"); err == nil {
		t.Fatal("accepted stale digest")
	}
	allow := recordstoretesting.RefuseWrites(t, db, "TRUE")
	if _, _, err := adopt(ctx, db, objects, sb.Name, digest); !recordstoretesting.Refused(err) {
		t.Fatalf("expected rollback: %v", err)
	}
	allow()
	unchanged()
	if _, _, err := adopt(ctx, db, objects, sb.Name, digest); err != nil {
		t.Fatal(err)
	}
	got, err := store.Get(ctx, client.ObjectKeyFromObject(sb))
	if err != nil || got.Spec.ScopeRuntimeState || got.Spec.HarnessStoreUID != plan.Slots[0].Volume.UID.String() || got.Spec.WorkspaceVolumeUID != plan.Slots[1].Volume.UID.String() {
		t.Fatalf("references: %v %v", got, err)
	}
	for _, slot := range plan.Slots {
		v, pin, err := store.Volume(ctx, slot.Volume.UID)
		if err != nil || v != slot.Volume || pin == nil || *pin != slot.Claim {
			t.Fatalf("binding: %v %v %v", v, pin, err)
		}
		if err := store.BeginVolumeDeletion(ctx, v.UID); err == nil {
			t.Fatal("unreserved")
		}
	}
	if _, _, err := adopt(ctx, db, objects, sb.Name, digest); err == nil {
		t.Fatal("repeated adoption")
	}
}
