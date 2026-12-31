package recordstoretesting

import (
	"testing"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/api/environmentpb"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/environmentapi"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/recordstore"
	"github.com/agentydragon/ducktape/agentplane/proto/volumepb"
	"github.com/google/uuid"
)

// Pool records an unlimited storage pool of class.
func Pool(t *testing.T, store *recordstore.Store, class string) uuid.UUID {
	t.Helper()
	key := uuid.NewString()
	pool, err := store.CreateStoragePool(t.Context(), recordstore.StoragePool{Name: "test-pool-" + key, Kubernetes: recordstore.KubernetesPool{StorageClass: class}}, "test-caller", key)
	if err != nil {
		t.Fatal(err)
	}
	return pool.UID
}

// Volume records a Volume of the Identity identityUID whose claim is ready in namespace.
func Volume(t *testing.T, store *recordstore.Store, namespace, identityUID string, purpose volumepb.VolumePurpose, layout environmentapi.VolumeLayout) string {
	t.Helper()
	identity, err := uuid.Parse(identityUID)
	if err != nil {
		t.Fatalf("Volume Identity UID %q: %v", identityUID, err)
	}
	v := recordstore.Volume{
		UID: uuid.New(), PoolUID: Pool(t, store, "fast"), IdentityUID: identity, Purpose: purpose, Layout: layout, CapacityBytes: 1 << 30,
	}
	if _, err := store.CreateVolume(t.Context(), v); err != nil {
		t.Fatal(err)
	}
	pin := recordstore.ClaimPin{Namespace: namespace, Name: "claim-" + v.UID.String(), UID: uuid.NewString()}
	if err := store.PinClaim(t.Context(), v.UID, pin); err != nil {
		t.Fatal(err)
	}
	return v.UID.String()
}

// PodSpec is a Pod spec naming these Volumes.
func PodSpec(workspace, harnessStore string) *environmentpb.EnvironmentSpec {
	return &environmentpb.EnvironmentSpec{
		Workspace:       &environmentpb.WorkspaceSource{Source: &environmentpb.WorkspaceSource_VolumeUid{VolumeUid: workspace}},
		HarnessStoreUid: harnessStore,
		Backend: &environmentpb.EnvironmentSpec_KubernetesPod{KubernetesPod: &environmentpb.KubernetesPod{
			Resources: &environmentpb.KubernetesResourceRequirements{
				Requests: &environmentpb.KubernetesResources{Cpu: "250m", Memory: "1Gi", EphemeralStorage: "2Gi"},
				Limits:   &environmentpb.KubernetesResources{Cpu: "2", Memory: "8Gi"},
			},
		}},
	}
}

// NewPodSpec is a Pod spec with new Volumes of the Identity identityUID.
func NewPodSpec(t *testing.T, store *recordstore.Store, namespace, identityUID string) *environmentpb.EnvironmentSpec {
	t.Helper()
	tree := environmentapi.VolumeLayout{Type: environmentapi.DirectoryTree}
	return PodSpec(
		Volume(t, store, namespace, identityUID, volumepb.VolumePurpose_VOLUME_PURPOSE_WORKSPACE, tree),
		Volume(t, store, namespace, identityUID, volumepb.VolumePurpose_VOLUME_PURPOSE_HARNESS_STORE, tree),
	)
}
