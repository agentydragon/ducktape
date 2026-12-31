package controller

import (
	"errors"
	"slices"
	"testing"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/environmentapi"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/recordstore"
	recordstoretesting "github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/recordstore/testing"
	"github.com/agentydragon/ducktape/agentplane/proto/volumepb"
	"github.com/google/uuid"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/equality"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

func TestChangedAttachedClaimRefusesResume(t *testing.T) {
	t.Parallel()
	changes := map[string]func(t *testing.T, r *Reconciler, c client.Client, pvc *corev1.PersistentVolumeClaim){
		"missing": func(t *testing.T, _ *Reconciler, c client.Client, pvc *corev1.PersistentVolumeClaim) {
			if err := c.Delete(t.Context(), pvc); err != nil {
				t.Fatal(err)
			}
		},
		"replaced": func(t *testing.T, _ *Reconciler, c client.Client, pvc *corev1.PersistentVolumeClaim) {
			if err := c.Delete(t.Context(), pvc); err != nil {
				t.Fatal(err)
			}
			pvc.ResourceVersion, pvc.UID = "", "replacement"
			if err := c.Create(t.Context(), pvc); err != nil {
				t.Fatal(err)
			}
		},
		"deleting": func(t *testing.T, _ *Reconciler, c client.Client, pvc *corev1.PersistentVolumeClaim) {
			pvc.Finalizers = []string{"test.example/hold"}
			if err := c.Update(t.Context(), pvc); err != nil {
				t.Fatal(err)
			}
			if err := c.Delete(t.Context(), pvc); err != nil {
				t.Fatal(err)
			}
		},
		"other mode": func(t *testing.T, _ *Reconciler, c client.Client, pvc *corev1.PersistentVolumeClaim) {
			mode := corev1.PersistentVolumeBlock
			if *pvc.Spec.VolumeMode == mode {
				mode = corev1.PersistentVolumeFilesystem
			}
			pvc.Spec.VolumeMode = &mode
			if err := c.Update(t.Context(), pvc); err != nil {
				t.Fatal(err)
			}
		},
		"other layout": func(t *testing.T, r *Reconciler, _ client.Client, pvc *corev1.PersistentVolumeClaim) {
			box := getEnvironment(t, r)
			other := environmentapi.VolumeLayout{Type: environmentapi.RawDiskImage, Filesystem: "ext4"}
			if pvc.Name == attachedState {
				box.Status.Volumes.State.Layout = other
			} else {
				box.Status.Volumes.Workspace.Layout = other
			}
			recordLegacyEnvironment(t, r, box)
		},
	}
	for kind, setup := range map[string]*corev1.ConfigMap{"pod": podSetupConfigMap("test-image:v1"), "vm": vmSetupConfigMap("test-guest:v1")} {
		for _, claim := range []string{attachedState, attachedWorkspace} {
			for name, change := range changes {
				t.Run(kind+"/"+claim+"/"+name, func(t *testing.T) {
					t.Parallel()
					r, c := newReconciler(t, true, setup.DeepCopy())
					reconcileOnce(t, r)
					setRunning(t, r, false)
					if kind == "pod" {
						quiesceSessions(t, r)
					}
					reconcileOnce(t, r)
					before := getVM(t, c)
					change(t, r, c, getOrNil[corev1.PersistentVolumeClaim](t, c, client.ObjectKey{Namespace: namespace, Name: claim}))

					setRunning(t, r, true)
					reconcileOnce(t, r)
					if reason := runningReason(t, r); reason != "VolumeLayoutMismatch" {
						t.Fatalf("Running reason = %s", reason)
					}
					if getPod(t, c) != nil {
						t.Fatal("a Pod started")
					}
					if before != nil && !equality.Semantic.DeepEqual(getVM(t, c).Spec, before.Spec) {
						t.Fatal("changed the halted VM")
					}
				})
			}
		}
	}
}

func TestLaunchGateKeepsEndedWorkloadBeforeReplacement(t *testing.T) {
	t.Parallel()
	r, c := newReconciler(t, true, podSetupConfigMap("test-image:v1"))
	reconcileOnce(t, r)
	pod := getPod(t, c)
	pod.Status.Phase = corev1.PodFailed
	if err := c.Status().Update(t.Context(), pod); err != nil {
		t.Fatal(err)
	}
	// The Identity goes, so no replacement may start: the gate must keep the ended Pod.
	deleteIdentity(t, r, defaultIdentityOf(t, r))
	reconcileOnce(t, r)
	if getPod(t, c) == nil {
		t.Fatal("the ended Pod went though nothing may replace it")
	}
}

func TestSealedSuspendedEnvironmentCanDeleteDespiteItsWorkspaceGone(t *testing.T) {
	t.Parallel()
	r, c := newReconciler(t, true, vmSetupConfigMap("test-guest:v1"))
	reconcileOnce(t, r)
	setRunning(t, r, false)
	reconcileOnce(t, r)
	environment := getEnvironment(t, r)
	meta.SetStatusCondition(&environment.Status.Conditions, metav1.Condition{Type: environmentapi.ConditionQuiesced, Status: metav1.ConditionTrue, Reason: "Quiesced", Message: "sealed before suspend", LastTransitionTime: metav1.NewTime(testNow)})
	if err := r.Rows.WriteStatus(t.Context(), environment); err != nil {
		t.Fatal(err)
	}
	if err := c.Delete(t.Context(), getWorkspacePVC(t, c)); err != nil {
		t.Fatal(err)
	}
	deleteEnvironment(t, r)
	// One pass deletes the VM, the next its other children, the last lets the Environment go.
	for range 3 {
		reconcileOnce(t, r)
	}
	if _, err := r.Rows.Get(t.Context(), environmentKey); !errors.Is(err, recordstore.ErrNotFound) {
		t.Fatalf("sealed Environment deletion blocked: %v", err)
	}
}

func TestAttachedClaimsSurviveTeardown(t *testing.T) {
	t.Parallel()
	r, c := newReconciler(t, true, podSetupConfigMap("test-image:v1"))
	reconcileOnce(t, r)
	deleteEnvironment(t, r)
	for range 5 {
		reconcileOnce(t, r)
	}
	if _, err := r.Rows.Get(t.Context(), environmentKey); !errors.Is(err, recordstore.ErrNotFound) {
		t.Fatalf("teardown: %v", err)
	}
	for _, pvc := range []*corev1.PersistentVolumeClaim{getPVC(t, c), getWorkspacePVC(t, c)} {
		if pvc == nil || pvc.UID != attachedClaimUID || !pvc.DeletionTimestamp.IsZero() {
			t.Fatalf("attached claim after teardown = %v", pvc)
		}
	}
}

func TestProvisionReservedVolumesBeforeLaunch(t *testing.T) {
	t.Parallel()
	r, c := newReconciler(t, true, podSetupConfigMap("test-image:v1"))
	box := getEnvironment(t, r)
	box.Spec.HarnessStoreUID = uuid.NewString()
	box.Spec.WorkspaceVolumeUID = uuid.NewString()
	box.Status.Volumes = nil
	identity := uuid.MustParse(box.Spec.Identity.UID)
	for _, v := range []recordstore.Volume{
		{UID: uuid.MustParse(box.Spec.HarnessStoreUID), PoolUID: recordstoretesting.Pool(t, r.Rows, "ssd"), IdentityUID: identity, Purpose: volumepb.VolumePurpose_VOLUME_PURPOSE_HARNESS_STORE, Layout: box.Spec.Backend.StateLayout(), CapacityBytes: 10 << 30},
		{UID: uuid.MustParse(box.Spec.WorkspaceVolumeUID), PoolUID: recordstoretesting.Pool(t, r.Rows, "hdd"), IdentityUID: identity, Purpose: volumepb.VolumePurpose_VOLUME_PURPOSE_WORKSPACE, Layout: box.Spec.Backend.WorkspaceLayout(), CapacityBytes: 100 << 30},
	} {
		if _, err := r.Rows.CreateVolume(t.Context(), v); err != nil {
			t.Fatal(err)
		}
	}
	recordLegacyEnvironment(t, r, box)
	reconcileOnce(t, r)
	b := getEnvironment(t, r).Status.Volumes
	if b == nil || b.State == nil || b.Workspace == nil || getPod(t, c) != nil {
		t.Fatalf("before launch: %+v", b)
	}
	reconcileOnce(t, r)
	pod := getPod(t, c)
	if pod == nil {
		t.Fatal(getEnvironment(t, r).Status)
	}
	for name, class := range map[string]string{b.State.Name: "ssd", b.Workspace.Name: "hdd"} {
		var pvc corev1.PersistentVolumeClaim
		if err := c.Get(t.Context(), types.NamespacedName{Namespace: namespace, Name: name}, &pvc); err != nil {
			t.Fatal(err)
		}
		if *pvc.Spec.StorageClassName != class || !slices.ContainsFunc(pod.Spec.Volumes, func(v corev1.Volume) bool {
			return v.PersistentVolumeClaim != nil && v.PersistentVolumeClaim.ClaimName == name
		}) {
			t.Fatalf("attachment %s: %v", name, pvc.Spec)
		}
	}
}
