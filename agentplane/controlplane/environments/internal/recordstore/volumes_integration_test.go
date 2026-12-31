package recordstore

import (
	"errors"
	"testing"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/environmentapi"
	"github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/migrations"
	harnesshostpb "github.com/agentydragon/ducktape/agentplane/harness_host/harnesshostpb"
	"github.com/agentydragon/ducktape/agentplane/proto/volumepb"
	"github.com/agentydragon/ducktape/agentplane/testing/postgres"
	"github.com/google/uuid"
	"google.golang.org/protobuf/proto"
)

func TestVolumePurposeStorageCompatibility(t *testing.T) {
	s := openMigrated(t)
	ctx := t.Context()
	pool := testPool(t, s, "fast")
	for purpose, spelling := range map[volumepb.VolumePurpose]string{
		volumepb.VolumePurpose_VOLUME_PURPOSE_WORKSPACE:     "Workspace",
		volumepb.VolumePurpose_VOLUME_PURPOSE_HARNESS_STORE: "HarnessStore",
	} {
		v := Volume{
			UID: uuid.New(), PoolUID: pool, IdentityUID: testIdentity, Purpose: purpose, Layout: environmentapi.VolumeLayout{Type: environmentapi.DirectoryTree},
			CapacityBytes: 1 << 30,
		}
		if _, err := s.CreateVolume(ctx, v); err != nil {
			t.Fatal(err)
		}
		row, err := s.queries.Volume(ctx, v.UID)
		if err != nil || row.Purpose != spelling {
			t.Fatalf("stored %v as %q, want %q: %v", purpose, row.Purpose, spelling, err)
		}
	}
}

func TestVolumeRetryCannotRebindRecreatedClaim(t *testing.T) {
	s := openMigrated(t)
	ctx := t.Context()
	request := Volume{UID: uuid.New(), PoolUID: testPool(t, s, "piraeus-ssd-local"), IdentityUID: testIdentity, CapacityBytes: 10 << 30, Purpose: volumepb.VolumePurpose_VOLUME_PURPOSE_HARNESS_STORE, Layout: environmentapi.VolumeLayout{Type: environmentapi.RawDiskImage, Filesystem: "ext4"}}
	v, err := s.CreateVolume(ctx, request)
	if err != nil || v.Kubernetes.StorageClass != "piraeus-ssd-local" {
		t.Fatalf("create: %+v %v", v, err)
	}
	if got, pin, err := s.Volume(ctx, v.UID); err != nil || got != v || pin != nil {
		t.Fatalf("before binding: %+v %+v %v", got, pin, err)
	}
	p := ClaimPin{Namespace: "dev", Name: "data", UID: "first"}
	if err := s.PinClaim(ctx, v.UID, p); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateVolume(ctx, request); err != nil {
		t.Fatal(err)
	}
	if err := s.PinClaim(ctx, v.UID, p); err != nil {
		t.Fatal(err)
	}
	other := request
	other.Purpose = volumepb.VolumePurpose_VOLUME_PURPOSE_WORKSPACE
	if _, err := s.CreateVolume(ctx, other); !errors.Is(err, ErrVolumeConflict) {
		t.Fatalf("changed purpose: %v", err)
	}
	replacement := p
	replacement.UID = "second"
	if err := s.PinClaim(ctx, v.UID, replacement); !errors.Is(err, ErrVolumeConflict) {
		t.Fatalf("replacement PVC: %v", err)
	}
	other = request
	other.PoolUID = testPool(t, s, "piraeus-ssd-local")
	if _, err := s.CreateVolume(ctx, other); !errors.Is(err, ErrVolumeConflict) {
		t.Fatalf("changed pool with the same class: %v", err)
	}
	other.UID = uuid.New()
	other.Purpose = volumepb.VolumePurpose_VOLUME_PURPOSE_WORKSPACE
	other.CapacityBytes = 100 << 30
	workspace, err := s.CreateVolume(ctx, other)
	if err != nil {
		t.Fatal(err)
	}
	if got, _, err := s.Volume(ctx, other.UID); err != nil || got != workspace {
		t.Fatalf("workspace request: %+v %v", got, err)
	}
	if err := s.PinClaim(ctx, other.UID, p); !errors.Is(err, ErrVolumeConflict) {
		t.Fatalf("duplicate claim: %v", err)
	}
	if err := s.PinClaim(ctx, other.UID, replacement); err != nil {
		t.Fatal(err)
	}
	if got, pin, err := s.Volume(ctx, v.UID); err != nil || got != v || pin == nil || *pin != p {
		t.Fatalf("original binding: %+v %+v %v", got, pin, err)
	}
}

func TestVolumeRejectsInconsistentLayout(t *testing.T) {
	s := openMigrated(t)
	pool := testPool(t, s, "piraeus-ssd-local")
	for _, layout := range []environmentapi.VolumeLayout{{Type: environmentapi.DirectoryTree, Filesystem: "ext4"}, {Type: environmentapi.BlockFilesystem}} {
		if _, err := s.CreateVolume(t.Context(), Volume{UID: uuid.New(), PoolUID: pool, IdentityUID: testIdentity, CapacityBytes: 10 << 30, Purpose: volumepb.VolumePurpose_VOLUME_PURPOSE_WORKSPACE, Layout: layout}); err == nil {
			t.Fatalf("accepted %+v", layout)
		}
	}
}

func TestVolumeReservationsFollowEnvironmentLifetime(t *testing.T) {
	s := openMigrated(t)
	ctx := t.Context()
	box := launchable(t, s, "first")
	volume := uuid.MustParse(box.Spec.HarnessStoreUID)
	workspace := box.Spec.WorkspaceVolumeUID
	// The workspace does not exist. Both the Environment and the first reservation must roll back.
	box.Spec.WorkspaceVolumeUID = uuid.NewString()
	if err := s.Create(ctx, box); !errors.Is(err, ErrVolumeConflict) {
		t.Fatalf("missing workspace: %v", err)
	}
	box.Spec.WorkspaceVolumeUID = workspace
	if err := s.Create(ctx, box); err != nil {
		t.Fatal(err)
	}
	// An older controller sees the same reservation, including its release on teardown.
	checkPriorOwner := func(want string) {
		t.Helper()
		var owner string
		if err := s.db.QueryRowContext(ctx, "SELECT COALESCE(environment_uid::text, '') FROM environment_volume WHERE uid=$1", volume).Scan(&owner); err != nil {
			t.Fatal(err)
		}
		if owner != want {
			t.Fatalf("prior controller sees owner %q, want %q", owner, want)
		}
	}
	checkPriorOwner(string(box.UID))
	if !get(t, s, box).Spec.ScopeRuntimeState {
		t.Fatal("new attachment would reload the prior Environment's runtime records")
	}
	if got := get(t, s, box).Status.Volumes.State; got.Name != volume.String() || got.UID != volume.String() {
		t.Fatal(got)
	}
	another := launchable(t, s, "second")
	another.Spec.HarnessStoreUID = volume.String()
	if err := s.Create(ctx, another); !errors.Is(err, ErrVolumeConflict) {
		t.Fatalf("concurrent host: %v", err)
	}
	if err := s.RequestDeletion(ctx, box); err != nil {
		t.Fatal(err)
	}
	if err := s.BeginVolumeDeletion(ctx, volume, false); !errors.Is(err, ErrVolumeConflict) {
		t.Fatalf("deletion before teardown: %v", err)
	}
	if err := s.Remove(ctx, box); err != nil {
		t.Fatal(err)
	}
	checkPriorOwner("")
	if err := s.BeginVolumeDeletion(ctx, volume, false); err != nil {
		t.Fatal(err)
	}
	if err := s.Create(ctx, another); !errors.Is(err, ErrVolumeConflict) {
		t.Fatalf("attached during deletion: %v", err)
	}
}

func TestCreateRequiresABackendAndBothVolumes(t *testing.T) {
	s := openMigrated(t)
	complete := launchable(t, s, "incomplete")
	for _, test := range []struct {
		remove func(*environmentapi.EnvironmentSpec)
		want   error
	}{
		{func(spec *environmentapi.EnvironmentSpec) { spec.Backend = nil }, ErrBackendRequired},
		{func(spec *environmentapi.EnvironmentSpec) { spec.HarnessStoreUID = "" }, ErrHarnessStoreRequired},
		{func(spec *environmentapi.EnvironmentSpec) { spec.WorkspaceVolumeUID = "" }, ErrWorkspaceRequired},
	} {
		box := complete.DeepCopy()
		test.remove(&box.Spec)
		if err := s.Create(t.Context(), box); !errors.Is(err, test.want) {
			t.Errorf("create = %v, want %v", err, test.want)
		}
	}
	if _, err := s.Get(t.Context(), complete.Key()); !errors.Is(err, ErrNotFound) {
		t.Fatalf("rejected launch left an Environment: %v", err)
	}
}

func TestEnsureClaimRunsOutsideTransactionAndRecoversLostCreateReplyBeforeDeletion(t *testing.T) {
	s := openMigrated(t)
	ctx := t.Context()
	v := Volume{UID: uuid.New(), PoolUID: testPool(t, s, "fast"), IdentityUID: testIdentity, Purpose: volumepb.VolumePurpose_VOLUME_PURPOSE_WORKSPACE, Layout: environmentapi.VolumeLayout{Type: environmentapi.DirectoryTree}, CapacityBytes: 1 << 30}
	if _, err := s.CreateVolume(ctx, v); err != nil {
		t.Fatal(err)
	}

	var provisionID uuid.UUID
	externalClaims := map[uuid.UUID]ClaimPin{}
	claim := ClaimPin{Namespace: testNamespace, Name: "volume-" + v.UID.String(), UID: "claim-uid"}
	lostReply := errors.New("PVC create reply lost")
	_, err := s.EnsureClaim(ctx, v.UID, func(token uuid.UUID) (ClaimPin, error) {
		provisionID = token
		// Deletion can read the committed attempt while provider I/O is in flight;
		// it must refuse to retire until the attempt is resolved.
		if err := s.BeginVolumeDeletion(ctx, v.UID, false); !errors.Is(err, ErrVolumeAllocationInProgress) {
			return ClaimPin{}, errors.New("allocation attempt was not durably visible outside the transaction")
		}
		externalClaims[token] = claim
		return ClaimPin{}, lostReply
	})
	if !errors.Is(err, lostReply) {
		t.Fatalf("first allocation = %v, want lost reply", err)
	}
	if started, err := s.ClaimProvisioningStarted(ctx, v.UID); err != nil || !started {
		t.Fatalf("allocation attempt state = %t, %v; want started", started, err)
	}
	if err := s.BeginVolumeDeletion(ctx, v.UID, false); !errors.Is(err, ErrVolumeAllocationInProgress) {
		t.Fatalf("deletion during uncertain allocation = %v", err)
	}
	got, err := s.EnsureClaim(ctx, v.UID, func(token uuid.UUID) (ClaimPin, error) {
		if token != provisionID {
			t.Fatalf("recovery token = %s, want original %s", token, provisionID)
		}
		return externalClaims[token], nil
	})
	if err != nil || got == nil || *got != claim {
		t.Fatalf("recovered claim = %+v, %v; want %+v", got, err, claim)
	}
	if started, err := s.ClaimProvisioningStarted(ctx, v.UID); err != nil || started {
		t.Fatalf("completed allocation state = %t, %v; want complete", started, err)
	}
	if err := s.BeginVolumeDeletion(ctx, v.UID, false); err != nil {
		t.Fatal(err)
	}
	if err := s.RetireVolume(ctx, v.UID); err != nil {
		t.Fatalf("retire after recovered and pinned allocation: %v", err)
	}
}

func TestHarnessStoreKeptAfterHostRelease(t *testing.T) {
	ctx := t.Context()
	url := integrationDatabase.Clone(t)
	db := postgres.Open(t, url)
	if err := migrations.Up(ctx, db); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `CREATE SCHEMA environment_records`); err != nil {
		t.Fatal(err)
	}
	raw, err := scopedURL(url, "environment_records")
	if err != nil {
		t.Fatal(err)
	}
	s, err := Open(ctx, raw, 4)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	pool := testPool(t, s, "fast")
	newVolume := func() uuid.UUID {
		t.Helper()
		uid := uuid.New()
		if _, err := s.CreateVolume(ctx, Volume{UID: uid, PoolUID: pool, IdentityUID: testIdentity, Purpose: volumepb.VolumePurpose_VOLUME_PURPOSE_HARNESS_STORE, Layout: environmentapi.VolumeLayout{Type: environmentapi.DirectoryTree}, CapacityBytes: 1 << 30}); err != nil {
			t.Fatal(err)
		}
		return uid
	}
	// A detached Session of a deleted Environment, closed or still open.
	retained := func(sessionID string, closed bool) uuid.UUID {
		t.Helper()
		uid := newVolume()
		pin, err := proto.Marshal(&harnesshostpb.NativeContinuation{HarnessStoreUid: uid.String()})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := db.ExecContext(ctx, `INSERT INTO public.session_record
 (session_id, environment_uid, spec, created_at, updated_at, environment_deleted_at,
  closed_at, state_value, harness_store_uid, native_continuation)
 VALUES ($1, gen_random_uuid(), '', now(), now(), now(), CASE WHEN $2::boolean THEN now() END, 1, $3, $4)`,
			sessionID, closed, uid, pin); err != nil {
			t.Fatal(err)
		}
		return uid
	}
	open := retained("open-session", false)
	if err := s.BeginVolumeDeletion(ctx, open, false); !errors.Is(err, ErrRetainedStore) {
		t.Fatalf("open Session reference: %v", err)
	}
	if err := s.BeginVolumeDeletion(ctx, open, true); err != nil {
		t.Fatalf("open Session reference to a missing claim: %v", err)
	}
	if err := s.BeginVolumeDeletion(ctx, retained("closed-session", true), false); err != nil {
		t.Fatalf("closed Session reference: %v", err)
	}
	if err := s.BeginVolumeDeletion(ctx, newVolume(), false); err != nil {
		t.Fatalf("unrelated store: %v", err)
	}
	if _, err := db.ExecContext(ctx, `ALTER TABLE public.session_record DROP CONSTRAINT session_continuation_is_indexed`); err != nil {
		t.Fatal(err)
	}
	unverified := newVolume()
	if err := s.BeginVolumeDeletion(ctx, unverified, false); !errors.Is(err, ErrHarnessStoreIndexUnavailable) {
		t.Fatalf("missing constraint: %v", err)
	}
	if _, err := db.ExecContext(ctx, `ALTER TABLE public.session_record ADD CONSTRAINT session_continuation_is_indexed
 CHECK ((native_continuation IS NULL) = (harness_store_uid IS NULL)) NOT VALID`); err != nil {
		t.Fatal(err)
	}
	if err := s.BeginVolumeDeletion(ctx, unverified, false); !errors.Is(err, ErrHarnessStoreIndexUnavailable) {
		t.Fatalf("unvalidated constraint: %v", err)
	}
	if _, deleting, err := s.VolumeReservation(ctx, unverified); deleting || err != nil {
		t.Fatalf("unverified store deletion state: %t, %v", deleting, err)
	}
}
