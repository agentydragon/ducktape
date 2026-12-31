package dispatcher

import (
	"bytes"
	"errors"
	"testing"

	dispatcherpb "github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/api/session_dispatcherpb"
	"github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/dispatcherconfig"
	"github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/internal/store"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"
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

// Check the exact creation bytes, including unknown fields, after a handoff.
func checkStoredPlacement(t *testing.T, queue *store.Store, id, uid string, want *sessionpb.SessionSpec, receipt []byte) int64 {
	t.Helper()
	var data, original []byte
	var projected string
	var version int64
	if err := queue.DB.QueryRowContext(t.Context(), "SELECT spec, creation_spec, environment_uid, version FROM session_record WHERE session_id=$1", id).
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
				checkStoredPlacement(t, queue, req.SessionId, environment.UID, want, nil)
			})
		}
	}
}

func legacyIdentityRequest(id, environmentUID string, identity *identitypb.Identity) *dispatcherpb.CreateSessionRequest {
	req := nativeCreateRequest(id, environmentUID, identity)
	req.Identity = proto.CloneOf(identity)
	req.IdentityUid = nil
	return req
}

func TestCreateSessionReplaysAcrossIdentityForms(t *testing.T) {
	ctx := admitted(t)
	service, queue, environment, identity := createSessionIdentityFixture(t)
	for _, direction := range []string{"legacy to UID", "UID to legacy"} {
		t.Run(direction, func(t *testing.T) {
			id := uuid.NewString()
			legacy := legacyIdentityRequest(id, environment.UID, identity)
			legacy.Identity.Name = "ignored-request-name"
			flat := proto.CloneOf(legacy)
			flat.Identity = nil
			flat.IdentityUid = proto.String(identity.GetUid())
			first, retry := legacy, flat
			if direction == "UID to legacy" {
				first, retry = flat, legacy
			}
			opened, err := service.CreateSession(ctx, first)
			if err != nil || opened.GetSession().GetSessionId() != id {
				t.Fatalf("create = %v, %v", opened, err)
			}
			version := checkStoredPlacement(t, queue, id, environment.UID, first.Spec, nil)
			replayed, err := service.CreateSession(ctx, retry)
			if err != nil || !proto.Equal(replayed, opened) {
				t.Fatalf("retry = %v, %v; want the original receipt %v", replayed, err, opened)
			}
			if got := checkStoredPlacement(t, queue, id, environment.UID, first.Spec, nil); got != version {
				t.Fatalf("retry changed Session version from %d to %d", version, got)
			}
		})
	}
}

func TestCreateSessionRejectsAmbiguousOrInvalidIdentity(t *testing.T) {
	ctx := admitted(t)
	service, _, environment, identity := createSessionIdentityFixture(t)
	for name, setIdentity := range map[string]func(*dispatcherpb.CreateSessionRequest){
		"neither":            func(req *dispatcherpb.CreateSessionRequest) { req.Identity = nil },
		"legacy without UID": func(req *dispatcherpb.CreateSessionRequest) { req.Identity.Uid = "" },
		"both with the same UID": func(req *dispatcherpb.CreateSessionRequest) {
			req.IdentityUid = proto.String(identity.GetUid())
		},
		"both with an empty UID field": func(req *dispatcherpb.CreateSessionRequest) {
			req.IdentityUid = proto.String("")
		},
		"not a UUID": func(req *dispatcherpb.CreateSessionRequest) {
			req.Identity = nil
			req.IdentityUid = proto.String("not-an-identity-uid")
		},
	} {
		t.Run(name, func(t *testing.T) {
			req := legacyIdentityRequest(uuid.NewString(), environment.UID, identity)
			setIdentity(req)
			if _, err := service.CreateSession(ctx, req); status.Code(err) != codes.InvalidArgument {
				t.Fatalf("CreateSession = %v; want INVALID_ARGUMENT", err)
			}
		})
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
