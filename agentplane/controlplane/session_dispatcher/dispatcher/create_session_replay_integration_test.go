package dispatcher

import (
	"bytes"
	"errors"
	"testing"
	"time"

	dispatcherpb "github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/api/session_dispatcherpb"
	"github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/dispatcherconfig"
	"github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/internal/store"
	"github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/migrations"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	"github.com/agentydragon/ducktape/agentplane/postgres/background"
	sessionpb "github.com/agentydragon/ducktape/agentplane/proto/session"
	"github.com/google/uuid"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/proto"
	"k8s.io/apimachinery/pkg/util/sets"
)

// Both placement variants used field 1 for a nested Environment name and UID.
func nestedCreateRequest(req *dispatcherpb.CreateSessionRequest, name, uid string) *dispatcherpb.CreateSessionRequest {
	old := proto.CloneOf(req)
	target := protowire.AppendString(protowire.AppendTag(nil, 1, protowire.BytesType), name)
	target = protowire.AppendString(protowire.AppendTag(target, 2, protowire.BytesType), uid)
	wire := protowire.AppendBytes(protowire.AppendTag(nil, 1, protowire.BytesType), target)
	if hosted := old.Spec.Placement.GetEnvironmentHosted(); hosted != nil {
		hosted.EnvironmentUid = ""
		hosted.ProtoReflect().SetUnknown(wire)
	} else {
		central := old.Spec.Placement.GetCentralSamplerV1()
		central.ExecutorEnvironmentUid = ""
		central.ProtoReflect().SetUnknown(wire)
	}
	return old
}

// Read before GetSession can normalize a nested placement. Only the immutable
// receipt must keep its exact original bytes, including unknown fields.
func checkStoredPlacement(t *testing.T, queue *store.Store, id, uid string, want *sessionpb.SessionSpec, receipt []byte) int64 {
	t.Helper()
	var data, original []byte
	var projected string
	var version int64
	if err := queue.DB.QueryRowContext(t.Context(), "SELECT spec, creation_spec, sandbox_uid, version FROM session WHERE session_id=$1", id).
		Scan(&data, &original, &projected, &version); err != nil {
		t.Fatal(err)
	}
	got := &sessionpb.SessionSpec{}
	if err := proto.Unmarshal(data, got); err != nil {
		t.Fatal(err)
	}
	if projected != uid || !proto.Equal(got, want) {
		t.Fatalf("stored UID and spec = %q, %v, want %q, %v", projected, got, uid, want)
	}
	if (original == nil) != (receipt == nil) || !bytes.Equal(original, receipt) {
		t.Fatalf("creation_spec = %x, want %x", original, receipt)
	}
	return version
}

func TestCreateSessionWritesUIDOnlyPlacements(t *testing.T) {
	ctx := admitted(t)
	service, queue, environment, identity := createSessionIdentityFixture(t)
	service.CentralTarget = &dispatcherconfig.CentralSampler{Target: proto.String("configured")}
	for kind, placement := range map[string]*sessionpb.SessionPlacement{
		"hosted": {Kind: &sessionpb.SessionPlacement_EnvironmentHosted{EnvironmentHosted: &sessionpb.EnvironmentHostedPlacement{
			EnvironmentUid: environment.UID, Harness: sessionpb.Harness_HARNESS_CODEX,
		}}},
		"central": {Kind: &sessionpb.SessionPlacement_CentralSamplerV1{CentralSamplerV1: &sessionpb.CentralSamplerV1Placement{
			ExecutorEnvironmentUid: environment.UID,
		}}},
	} {
		want := &sessionpb.SessionSpec{Placement: placement}
		for _, encoding := range []string{"uid", "nested"} {
			t.Run(kind+"/"+encoding, func(t *testing.T) {
				req := &dispatcherpb.CreateSessionRequest{SessionId: uuid.NewString(), Identity: identity, Spec: proto.CloneOf(want)}
				if encoding == "nested" {
					req = nestedCreateRequest(req, environment.Name, environment.UID)
				}
				opened, err := service.CreateSession(ctx, req)
				if err != nil || opened.GetSession().GetPlacementGeneration() != 1 || !proto.Equal(opened.GetSession().GetPlacement(), placement) {
					t.Fatalf("fresh create = %v, %v", opened, err)
				}
				checkStoredPlacement(t, queue, req.SessionId, environment.UID, want, nil)
			})
		}
	}
}

func TestCreateSessionReplaysNestedReceiptAfterHandoff(t *testing.T) {
	ctx := admitted(t)
	queue := testStore(t, 3)
	inventory := &authorityInventory{snapshot: EnvironmentSnapshot{Name: "host", UID: environmentUID}, identity: testExecutionIdentity()}
	service := &Service{Store: queue, DispatcherServices: sets.New(peertls.AppURI), Environments: inventory}
	id := uuid.NewString()
	uidOnly := nativeCreateRequest(id, environmentUID, testExecutionIdentity())
	uidOnly.SetupScript = proto.String("echo original\n")
	uidOnly.Spec.Instructions = "original"
	// Unrecognized, non-reserved SessionSpec fields participate in retry identity.
	uidOnly.Spec.ProtoReflect().SetUnknown(protowire.AppendVarint(protowire.AppendTag(nil, 100, protowire.VarintType), 7))
	original := nestedCreateRequest(uidOnly, "host", environmentUID)
	receipt, err := store.Wire(original.Spec)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := service.CreateSession(ctx, proto.CloneOf(original)); err != nil {
		t.Fatal(err)
	}
	// Simulate the old writer. Let the real handoff copy spec to creation_spec.
	if _, err := queue.DB.ExecContext(ctx, "UPDATE session SET spec=$1 WHERE session_id=$2", receipt, id); err != nil {
		t.Fatal(err)
	}
	attached := attachWithRestoreRetry(t, ctx, queue, id)
	destination := attached.GetPlacement().GetEnvironmentHosted().GetEnvironmentUid()
	moved := proto.CloneOf(uidOnly)
	moved.Spec.Placement.GetEnvironmentHosted().EnvironmentUid = destination
	version := checkStoredPlacement(t, queue, id, destination, moved.Spec, receipt)

	// The original host is gone. Recovery uses the receipt and returns the
	// current generation even if the inventory cannot answer a fresh admission.
	inventory.failEnvironmentRead(errors.New("inventory unavailable"))
	for _, retry := range []*dispatcherpb.CreateSessionRequest{original, uidOnly} {
		got, err := service.CreateSession(ctx, retry)
		if err != nil || !proto.Equal(got.GetSession(), attached) {
			t.Fatalf("original create retry = %v, %v, want %v", got, err, attached)
		}
	}
	changedSetup := proto.CloneOf(original)
	changedSetup.SetupScript = proto.String("echo changed\n")
	changedSpec := proto.CloneOf(original)
	changedSpec.Spec.ProtoReflect().SetUnknown(nil)
	for name, retry := range map[string]*dispatcherpb.CreateSessionRequest{
		"current destination":            moved,
		"same name with replacement UID": nestedCreateRequest(uidOnly, "host", destination),
		"changed setup":                  changedSetup,
		"missing unknown field":          changedSpec,
	} {
		if _, err := service.CreateSession(ctx, retry); status.Code(err) != codes.AlreadyExists {
			t.Errorf("%s: got %v, want AlreadyExists", name, err)
		}
	}
	if got := checkStoredPlacement(t, queue, id, destination, moved.Spec, receipt); got != version {
		t.Fatalf("create retries changed Session version from %d to %d", version, got)
	}
}

// Exercise both serializations of the migration and CompleteHandoff. Before
// handoff, spec itself is the receipt. Afterwards creation_spec may legitimately
// pin a different Environment from the one the migration must validate.
func TestCreateRetryAcrossPlacementMigrationAndHandoff(t *testing.T) {
	for _, when := range []string{"before handoff", "after handoff"} {
		t.Run(when, func(t *testing.T) {
			ctx := admitted(t)
			queue := testStore(t, 3)
			service := &Service{
				Store: queue, DispatcherServices: sets.New(peertls.AppURI),
				Environments: testCatalog{environment: EnvironmentSnapshot{Name: "host", UID: environmentUID}},
			}
			id := uuid.NewString()
			create := nativeCreateRequest(id, environmentUID, testExecutionIdentity())
			create.SetupScript = proto.String("echo original\n")
			create.Spec.Instructions = "retain across handoff"
			old := nestedCreateRequest(create, "host", environmentUID)
			if _, err := service.CreateSession(ctx, old); err != nil {
				t.Fatal(err)
			}
			writeOldSpec := func(req *dispatcherpb.CreateSessionRequest) []byte {
				t.Helper()
				wire, err := store.Wire(req.Spec)
				if err != nil {
					t.Fatal(err)
				}
				if _, err := queue.DB.ExecContext(ctx, "UPDATE session SET spec=$1 WHERE session_id=$2", wire, id); err != nil {
					t.Fatal(err)
				}
				return wire
			}
			migrate := migrations.Background.RequireFinished("session_placement_uid", background.Options{
				Lease: time.Minute, LockTimeout: time.Second, Poll: time.Second, MaxRetainedWAL: 1 << 30,
			})
			receipt := writeOldSpec(old)
			if when == "before handoff" {
				if err := migrate(ctx, queue.DB); err != nil {
					t.Fatal(err)
				}
				checkStoredPlacement(t, queue, id, environmentUID, create.Spec, nil)
				if _, err := service.CreateSession(ctx, old); err != nil {
					t.Fatalf("retry with implicit receipt: %v", err)
				}
				var err error
				receipt, err = store.Wire(create.Spec)
				if err != nil {
					t.Fatal(err)
				}
			}
			attached := attachWithRestoreRetry(t, ctx, queue, id)
			uid := attached.GetPlacement().GetEnvironmentHosted().GetEnvironmentUid()
			moved := proto.CloneOf(create)
			moved.Spec.Placement.GetEnvironmentHosted().EnvironmentUid = uid
			if when == "after handoff" {
				writeOldSpec(nestedCreateRequest(moved, "host", uid))
				if err := migrate(ctx, queue.DB); err != nil {
					t.Fatal(err)
				}
			}
			checkStoredPlacement(t, queue, id, uid, moved.Spec, receipt)
			for _, retry := range []*dispatcherpb.CreateSessionRequest{old, create} {
				got, err := service.CreateSession(ctx, retry)
				if err != nil || !proto.Equal(got.GetSession(), attached) {
					t.Fatalf("create retry = %v, %v, want %v", got, err, attached)
				}
			}
			if _, err := service.CreateSession(ctx, moved); status.Code(err) != codes.AlreadyExists {
				t.Fatalf("destination accepted as original target: %v", err)
			}
		})
	}
}
