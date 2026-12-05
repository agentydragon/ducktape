package recordstore

import (
	"encoding/json"
	"testing"

	sandboxapi "github.com/agentydragon/ducktape/agentplane/sandboxes/api"
	"github.com/agentydragon/ducktape/agentplane/testing/kubeapiserver"
	"github.com/agentydragon/ducktape/agentplane/testing/testscheme"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

func TestClientKeepsSandboxesInRowsUnderTheirAnchors(t *testing.T) {
	store, _ := openMigrated(t)
	server := kubeapiserver.StartForTest(t)
	objects, err := client.New(server.Config, client.Options{Scheme: testscheme.New(t)})
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	if err := objects.Create(ctx, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: testNamespace}}); err != nil {
		t.Fatal(err)
	}
	records := Client{Client: objects, Store: store, Anchors: objects}
	anchorOf := func(sandbox *sandboxapi.Sandbox) *sandboxapi.Sandbox {
		t.Helper()
		var anchor sandboxapi.Sandbox
		if err := objects.Get(ctx, client.ObjectKeyFromObject(sandbox), &anchor); err != nil {
			t.Fatal(err)
		}
		return &anchor
	}

	sandbox := testSandbox("test-box", "", "test-template", "")
	sandbox.Finalizers = []string{testFinalizer}
	if err := records.Create(ctx, sandbox); err != nil {
		t.Fatal(err)
	}
	if anchor := anchorOf(sandbox); sandbox.UID == "" || anchor.UID != sandbox.UID {
		t.Fatalf("recorded UID %q under an anchor with UID %q", sandbox.UID, anchor.UID)
	}
	if err := records.Create(ctx, testSandbox("test-box", "", "test-template", "")); !apierrors.IsAlreadyExists(err) {
		t.Fatalf("a second create of the name returned %v", err)
	}

	// EnvironmentService patches spec under UID and resource version preconditions.
	patch := func(version string) client.Patch {
		data, err := json.Marshal(map[string]any{
			"metadata": map[string]any{"uid": sandbox.UID, "resourceVersion": version},
			"spec":     map[string]any{"running": false},
		})
		if err != nil {
			t.Fatal(err)
		}
		return client.RawPatch(types.MergePatchType, data)
	}
	stale := sandbox.ResourceVersion
	if err := records.Patch(ctx, sandbox, patch(sandbox.ResourceVersion)); err != nil {
		t.Fatal(err)
	}
	if sandbox.Spec.Running || sandbox.Generation != 2 || sandbox.Spec.Template != "test-template" {
		t.Fatalf("patched %+v, want the template kept, not running, generation 2", sandbox)
	}
	if err := records.Patch(ctx, sandbox, patch(stale)); !apierrors.IsConflict(err) {
		t.Fatalf("a patch at an older version returned %v", err)
	}
	// The lifecycle policy patches from the object it read.
	read := sandbox.DeepCopy()
	sandbox.Spec.Running, sandbox.Spec.WakeGeneration = true, 1
	if err := records.Patch(ctx, sandbox, client.MergeFromWithOptions(read, client.MergeFromWithOptimisticLock{})); err != nil {
		t.Fatal(err)
	}
	sandbox.Status.OperatingMode = sandboxapi.OperatingModeRunning
	if err := records.Status().Update(ctx, sandbox); err != nil {
		t.Fatal(err)
	}

	var row sandboxapi.Sandbox
	if err := records.Get(ctx, client.ObjectKeyFromObject(sandbox), &row); err != nil {
		t.Fatal(err)
	}
	if !row.Spec.Running || row.Spec.WakeGeneration != 1 || row.Status.OperatingMode != sandboxapi.OperatingModeRunning {
		t.Fatalf("read %+v from the row", row)
	}
	if anchor := anchorOf(sandbox); anchor.Spec.WakeGeneration != 0 || anchor.Status.OperatingMode != "" {
		t.Fatalf("the anchor changed: %+v", anchor)
	}

	for _, selected := range []struct {
		field, value string
		want         int
	}{{templateField, "test-template", 1}, {templateField, "test-template-other", 0}} {
		var sandboxes sandboxapi.SandboxList
		if err := records.List(ctx, &sandboxes, client.InNamespace(testNamespace), client.MatchingFields{selected.field: selected.value}); err != nil {
			t.Fatal(err)
		}
		if len(sandboxes.Items) != selected.want {
			t.Errorf("%s=%s listed %d Sandboxes, want %d", selected.field, selected.value, len(sandboxes.Items), selected.want)
		}
	}

	if err := records.Delete(ctx, sandbox, client.Preconditions{UID: &sandbox.UID}); err != nil {
		t.Fatal(err)
	}
	if err := records.RemoveAnchor(ctx, client.ObjectKeyFromObject(sandbox)); err != nil {
		t.Fatal(err)
	}
	anchorOf(sandbox)
	if err := records.Get(ctx, client.ObjectKeyFromObject(sandbox), sandbox); err != nil {
		t.Fatal(err)
	}
	sandbox.Finalizers = nil
	if err := records.Update(ctx, sandbox); err != nil {
		t.Fatal(err)
	}
	if err := records.RemoveAnchor(ctx, client.ObjectKeyFromObject(sandbox)); err == nil {
		t.Fatal("removed an anchor whose finalizer holds it")
	}
	held := anchorOf(sandbox)
	held.Finalizers = nil
	if err := objects.Update(ctx, held); err != nil {
		t.Fatal(err)
	}
	if err := records.RemoveAnchor(ctx, client.ObjectKeyFromObject(sandbox)); err != nil {
		t.Fatal(err)
	}
	var anchor sandboxapi.Sandbox
	if err := objects.Get(ctx, client.ObjectKeyFromObject(sandbox), &anchor); !apierrors.IsNotFound(err) {
		t.Fatalf("the anchor of a removed row read %v, want NotFound", err)
	}
}
