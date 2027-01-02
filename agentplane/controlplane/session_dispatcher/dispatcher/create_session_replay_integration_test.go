package dispatcher

import (
	"bytes"
	"database/sql"
	"errors"
	"testing"

	dispatcherpb "github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/api/session_dispatcherpb"
	"github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/dispatcherconfig"
	"github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/internal/store"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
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
		central.ExecutorEnvironmentUid = nil
		central.ProtoReflect().SetUnknown(wire)
	}
	return old
}

// Check the exact creation bytes, including unknown fields, after a handoff.
func checkStoredPlacement(t *testing.T, queue *store.Store, id, uid string, want *sessionpb.SessionSpec, receipt []byte) int64 {
	t.Helper()
	var data, original []byte
	var projected sql.NullString
	var version int64
	if err := queue.DB.QueryRowContext(t.Context(), "SELECT spec, creation_spec, environment_uid, version FROM session_record WHERE session_id=$1", id).
		Scan(&data, &original, &projected, &version); err != nil {
		t.Fatal(err)
	}
	got := &sessionpb.SessionSpec{}
	if err := proto.Unmarshal(data, got); err != nil {
		t.Fatal(err)
	}
	if projected != (sql.NullString{String: uid, Valid: uid != ""}) || !proto.Equal(got, want) {
		t.Fatalf("stored UID and spec = %v, %v, want %q, %v", projected, got, uid, want)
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
		"central": samplerSpec(nil).GetPlacement(),
	} {
		want := &sessionpb.SessionSpec{Placement: placement}
		for _, encoding := range []string{"uid", "nested"} {
			t.Run(kind+"/"+encoding, func(t *testing.T) {
				req := &dispatcherpb.CreateSessionRequest{SessionId: uuid.NewString(), IdentityUid: new(identity.GetUid()), Spec: proto.CloneOf(want)}
				if encoding == "nested" {
					if _, err := service.CreateSession(ctx, nestedCreateRequest(req, environment.Name, environment.UID)); status.Code(err) != codes.InvalidArgument {
						t.Fatalf("retired placement: %v", err)
					}
					return
				}
				opened, err := service.CreateSession(ctx, req)
				if err != nil || opened.GetSession().GetPlacementGeneration() != 1 || !proto.Equal(opened.GetSession().GetPlacement(), placement) {
					t.Fatalf("fresh create = %v, %v", opened, err)
				}
				uid := environment.UID
				if placement.GetCentralSamplerV1() != nil {
					uid = ""
				}
				checkStoredPlacement(t, queue, req.SessionId, uid, want, nil)
			})
		}
	}
}

func TestCreateSessionRejectsRetiredIdentityField(t *testing.T) {
	service, _, environment, identity := createSessionIdentityFixture(t)
	client := createSessionValidationClient(t, service)
	req := nativeCreateRequest(uuid.NewString(), environment.UID, identity)
	req.IdentityUid = nil
	nested := protowire.AppendString(protowire.AppendTag(nil, 2, protowire.BytesType), identity.GetUid())
	req.ProtoReflect().SetUnknown(protowire.AppendBytes(protowire.AppendTag(nil, 9, protowire.BytesType), nested))
	if _, err := client.CreateSession(t.Context(), req); status.Code(err) != codes.InvalidArgument {
		t.Fatalf("CreateSession with only the retired identity field = %v; want INVALID_ARGUMENT", err)
	}
}

func TestCreateSessionReplaysReceiptAfterHandoff(t *testing.T) {
	ctx := admitted(t)
	queue := testStore(t, 3)
	inventory := &authorityInventory{snapshot: EnvironmentSnapshot{Name: "host", UID: environmentUID}, identity: testExecutionIdentity()}
	service := &Service{IdentityNames: identityNames(testExecutionIdentity()), Store: queue, DispatcherServices: sets.New(peertls.AppURI), Environments: inventory}
	id := uuid.NewString()
	original := nativeCreateRequest(id, environmentUID, testExecutionIdentity())
	original.SetupScript = proto.String("echo original\n")
	original.Spec.Instructions = "original"
	// Unrecognized, non-reserved SessionSpec fields participate in retry identity.
	original.Spec.ProtoReflect().SetUnknown(protowire.AppendVarint(protowire.AppendTag(nil, 100, protowire.VarintType), 7))
	receipt, err := store.Wire(original.Spec)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := service.CreateSession(ctx, proto.CloneOf(original)); err != nil {
		t.Fatal(err)
	}
	attached := attachWithRestoreRetry(t, ctx, queue, id)
	destination := attached.GetPlacement().GetEnvironmentHosted().GetEnvironmentUid()
	moved := proto.CloneOf(original)
	moved.Spec.Placement.GetEnvironmentHosted().EnvironmentUid = destination
	version := checkStoredPlacement(t, queue, id, destination, moved.Spec, receipt)

	// The original host is gone. Recovery uses the receipt and returns the
	// current generation even if the inventory cannot answer a fresh admission.
	inventory.failEnvironmentRead(errors.New("inventory unavailable"))
	got, err := service.CreateSession(ctx, original)
	if err != nil || !proto.Equal(got.GetSession(), attached) {
		t.Fatalf("original create retry = %v, %v, want %v", got, err, attached)
	}
	changedSetup := proto.CloneOf(original)
	changedSetup.SetupScript = proto.String("echo changed\n")
	changedSpec := proto.CloneOf(original)
	changedSpec.Spec.ProtoReflect().SetUnknown(nil)
	for name, retry := range map[string]*dispatcherpb.CreateSessionRequest{
		"current destination":   moved,
		"retired target":        nestedCreateRequest(original, "host", environmentUID),
		"changed setup":         changedSetup,
		"missing unknown field": changedSpec,
	} {
		if _, err := service.CreateSession(ctx, retry); status.Code(err) != codes.AlreadyExists {
			t.Errorf("%s: got %v, want AlreadyExists", name, err)
		}
	}
	if got := checkStoredPlacement(t, queue, id, destination, moved.Spec, receipt); got != version {
		t.Fatalf("create retries changed Session version from %d to %d", version, got)
	}
}
