package retained

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"testing"

	harnesshostpb "github.com/agentydragon/ducktape/agentplane/harness_host/harnesshostpb"
	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"

	"github.com/agentydragon/ducktape/agentplane/env/runtime/internal/cosistate"
	"github.com/agentydragon/ducktape/agentplane/env/runtime/internal/lifecycle"
	sessionpb "github.com/agentydragon/ducktape/agentplane/proto/session"
	"github.com/cosi-project/runtime/pkg/resource"
	"github.com/cosi-project/runtime/pkg/state"
	"github.com/cosi-project/runtime/pkg/state/impl/inmem"
	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/proto"
)

func TestSessionRecordsUseCOSIState(t *testing.T) {
	root := t.TempDir()
	resources := state.WrapCore(inmem.NewState())
	store, err := NewStore(root, resources)
	if err != nil {
		t.Fatal(err)
	}
	budget := int64(32768)
	native := "native-session"
	wantScript := []byte("printf 'exact \\t'\n")
	record := &Record{Placement: &sessionpb.EnvironmentHostedPlacement{EnvironmentUid: "environment-uid", Harness: sessionpb.Harness_HARNESS_CLAUDE}, Cwd: "/workspace", InitialModel: "route/model", TotalContextBudgetTokens: &budget, SetupScript: bytes.Clone(wantScript), EventSourceId: "source", NativeSessionId: &native, ExecutionIdentity: &identitypb.Identity{Name: "identity", Uid: "uid"}}
	if err := store.Write("session-1", record); err != nil {
		t.Fatal(err)
	}
	budget = 1
	native = "changed"
	record.SetupScript[0] = 'X'
	record.ExecutionIdentity.Name = "changed"
	read, err := store.Read("session-1")
	if err != nil {
		t.Fatal(err)
	}
	if *read.TotalContextBudgetTokens != 32768 || *read.NativeSessionId != "native-session" || !bytes.Equal(read.SetupScript, wantScript) || read.ExecutionIdentity.GetName() != "identity" {
		t.Fatalf("record = %+v", read)
	}
	*read.NativeSessionId = "mutated"
	read.SetupScript[0] = 'X'
	read.ExecutionIdentity.Name = "mutated"
	again, err := store.Read("session-1")
	if err != nil || *again.NativeSessionId != "native-session" || !bytes.Equal(again.SetupScript, wantScript) || again.ExecutionIdentity.GetName() != "identity" {
		t.Fatalf("mutated resource: %+v, %v", again, err)
	}
	ids, err := store.SessionIDs()
	if err != nil || len(ids) != 1 || ids[0] != "session-1" {
		t.Fatalf("IDs = %v, %v", ids, err)
	}
	if _, err := os.Stat(filepath.Join(root, "session-1", "session.json")); !os.IsNotExist(err) {
		t.Fatalf("unexpected Session JSON file: %v", err)
	}
	legacyDir := filepath.Join(root, "unregistered")
	if err := os.Mkdir(legacyDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(legacyDir, "session.json"), []byte(`{"harness":"HARNESS_CLAUDE"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if exists, err := store.Exists("unregistered"); err != nil || exists {
		t.Fatalf("file was accepted as a Session: %t, %v", exists, err)
	}
	ids, err = store.SessionIDs()
	if err != nil || len(ids) != 1 || ids[0] != "session-1" {
		t.Fatalf("file affected Session IDs: %v, %v", ids, err)
	}
}

func TestNativeIdentityUpdatePreservesReservationThroughRestart(t *testing.T) {
	root := t.TempDir()
	resources, backing, err := cosistate.Open(lifecycle.Namespace, testStore(root, SessionRecordRegistration()))
	if err != nil {
		t.Fatal(err)
	}
	const pin = "00000000-0000-4000-8000-000000000003"
	store, err := OpenStore(filepath.Join(root, "sessions"), resources, pin)
	if err != nil {
		t.Fatal(err)
	}
	record := &Record{Placement: &sessionpb.EnvironmentHostedPlacement{EnvironmentUid: "environment-uid", Harness: sessionpb.Harness_HARNESS_CLAUDE}, Cwd: "/workspace", InitialModel: "old-model", InitialReasoningEffort: "old-effort", EventSourceId: "source"}
	unknown := []byte{0xa0, 0x06, 0x07} // Field 100, varint 7.
	record.ProtoReflect().SetUnknown(unknown)
	if err := store.Write("session", record); err != nil {
		t.Fatal(err)
	}
	if err := store.FenceAdmission("session"); err != nil {
		t.Fatal(err)
	}
	if err := store.UpdateNativeSessionID("session", "native-session"); err != nil {
		t.Fatal(err)
	}
	if err := backing.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, reopenedBacking, err := cosistate.Open(lifecycle.Namespace, testStore(root, SessionRecordRegistration()))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = reopenedBacking.Close() })
	for _, uid := range []string{"", "00000000-0000-4000-8000-000000000004"} {
		wrong, err := OpenStore(filepath.Join(root, "sessions"), reopened, uid)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := wrong.Read("session"); err == nil {
			t.Fatalf("restored with incorrect store %q", uid)
		}
		if err := wrong.UpdateNativeSessionID("session", "other"); err == nil {
			t.Fatal("changed native ID through a different store")
		}
	}
	restored, err := OpenStore(filepath.Join(root, "sessions"), reopened, pin)
	if err != nil {
		t.Fatal(err)
	}
	restoredRecord, err := restored.Read("session")
	if err != nil {
		t.Fatal(err)
	}
	if !restoredRecord.AdmissionFenced {
		t.Fatal("native ID update or restart reopened fenced admission")
	}
	if restoredRecord.InitialModel != "old-model" || restoredRecord.InitialReasoningEffort != "old-effort" || restoredRecord.NativeSessionId == nil || *restoredRecord.NativeSessionId != "native-session" || restoredRecord.EventSourceId != "source" || !bytes.Equal(restoredRecord.ProtoReflect().GetUnknown(), unknown) {
		t.Fatalf("restored concurrent updates = %+v", restoredRecord)
	}
}

func TestLoadUpgradesNestedPlacementInDurableSessionRecord(t *testing.T) {
	root := t.TempDir()
	stateDir := filepath.Join(root, "state")
	if err := os.Mkdir(stateDir, 0o700); err != nil {
		t.Fatal(err)
	}
	uid := "00000000-0000-4000-8000-000000000123"
	unrelated := []byte{0xa0, 0x06, 0x07} // Field 100, varint 7.
	placementUnknown := append(legacyEnvironmentPlacement("worker", uid), unrelated...)
	identity := &identitypb.Identity{Name: "execution-identity", Uid: "00000000-0000-4000-8000-000000000124"}
	record := &Record{
		Placement:         &sessionpb.EnvironmentHostedPlacement{Harness: sessionpb.Harness_HARNESS_CLAUDE},
		ExecutionIdentity: identity,
		HarnessStoreUid:   "00000000-0000-4000-8000-000000000125",
		NativeSessionId:   proto.String("native-session"),
		Handoff: &harnesshostpb.InspectHandoffRequest{
			SessionId: "session", ExecutionIdentity: identity, DestinationEnvironmentUid: uid,
		},
		HandoffSeal: &sessionpb.Sealed{Cursor: 9, IncarnationUid: proto.String("00000000-0000-4000-8000-000000000126")},
		Cwd:         "/workspace", InitialModel: "route/model", EventSourceId: "event-source",
	}
	record.Placement.ProtoReflect().SetUnknown(placementUnknown)
	record.ProtoReflect().SetUnknown([]byte{0xa8, 0x06, 0x09}) // Field 101, varint 9.
	seedCOSIRecord(t, stateDir, "session", record)

	resources, backing, err := cosistate.Open(lifecycle.Namespace, testStore(stateDir, SessionRecordRegistration()))
	if err != nil {
		t.Fatal(err)
	}
	store, err := OpenStore(filepath.Join(stateDir, "sessions"), resources, record.HarnessStoreUid)
	if err != nil {
		t.Fatal(err)
	}
	expected := proto.CloneOf(record)
	expected.Placement.EnvironmentUid = uid
	expected.Placement.ProtoReflect().SetUnknown(unrelated)
	got, err := store.Read("session")
	if err != nil || !proto.Equal(got, expected) {
		t.Fatalf("upgraded durable Session = %v, %v; want %v", got, err, expected)
	}
	if err := backing.Close(); err != nil {
		t.Fatal(err)
	}

	// The upgrade is durable: the next process reads the direct placement.
	reopened, reopenedBacking, err := cosistate.Open(lifecycle.Namespace, testStore(stateDir, SessionRecordRegistration()))
	if err != nil {
		t.Fatal(err)
	}
	defer reopenedBacking.Close()
	reopenedStore, err := OpenStore(filepath.Join(stateDir, "sessions"), reopened, record.HarnessStoreUid)
	if err != nil {
		t.Fatal(err)
	}
	reopenedRecord, err := reopenedStore.Read("session")
	if err != nil || !proto.Equal(reopenedRecord, expected) {
		t.Fatalf("reopened durable Session = %v, %v; want %v", reopenedRecord, err, expected)
	}
}

func TestLoadRejectsAmbiguousNestedPlacementWithoutWriting(t *testing.T) {
	uid := "00000000-0000-4000-8000-000000000223"
	validNested := nestedEnvironment("worker", uid)
	duplicateUID := append(bytes.Clone(validNested), appendStringField(nil, 2, uid)...)
	unknownNested := appendStringField(bytes.Clone(validNested), 3, "future")
	tests := []struct {
		name   string
		direct string
		wire   []byte
	}{
		{name: "mixed direct and nested", direct: uid, wire: placementField(validNested)},
		{name: "duplicate nested UID", wire: placementField(duplicateUID)},
		{name: "noncanonical nested UID", wire: legacyEnvironmentPlacement("worker", "not-a-uid")},
		{name: "unknown nested field", wire: placementField(unknownNested)},
		{name: "wrong outer wire type", wire: protowire.AppendVarint(protowire.AppendTag(nil, 1, protowire.VarintType), 1)},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			root := t.TempDir()
			stateDir := filepath.Join(root, "state")
			if err := os.Mkdir(stateDir, 0o700); err != nil {
				t.Fatal(err)
			}
			record := &Record{Placement: &sessionpb.EnvironmentHostedPlacement{
				EnvironmentUid: test.direct, Harness: sessionpb.Harness_HARNESS_CLAUDE,
			}}
			record.Placement.ProtoReflect().SetUnknown(test.wire)
			seedCOSIRecord(t, stateDir, "session", record)

			resources, backing, err := cosistate.Open(lifecycle.Namespace, testStore(stateDir, SessionRecordRegistration()))
			if err != nil {
				t.Fatal(err)
			}
			_, loadErr := resources.Get(t.Context(), SessionResource("session", &Record{}).Metadata())
			if loadErr == nil {
				_ = backing.Close()
				t.Fatal("loaded ambiguous persisted placement")
			}
			if err := backing.Close(); err != nil {
				t.Fatal(err)
			}
			persisted := readUnvalidatedCOSIRecord(t, stateDir, "session")
			if !proto.Equal(persisted, record) {
				t.Fatalf("failed upgrade changed persisted Session: %v; want %v", persisted, record)
			}
		})
	}
}

func TestLoadDoesNotPersistEarlierUpgradeWhenLaterRecordIsInvalid(t *testing.T) {
	root := t.TempDir()
	stateDir := filepath.Join(root, "state")
	if err := os.Mkdir(stateDir, 0o700); err != nil {
		t.Fatal(err)
	}
	uid := "00000000-0000-4000-8000-000000000323"
	valid := &Record{Placement: &sessionpb.EnvironmentHostedPlacement{Harness: sessionpb.Harness_HARNESS_CLAUDE}}
	valid.Placement.ProtoReflect().SetUnknown(legacyEnvironmentPlacement("worker", uid))
	invalid := &Record{Placement: &sessionpb.EnvironmentHostedPlacement{
		EnvironmentUid: uid, Harness: sessionpb.Harness_HARNESS_CLAUDE,
	}}
	invalid.Placement.ProtoReflect().SetUnknown(legacyEnvironmentPlacement("worker", uid))
	seedCOSIRecord(t, stateDir, "a-valid", valid)
	seedCOSIRecord(t, stateDir, "z-invalid", invalid)

	resources, backing, err := cosistate.Open(lifecycle.Namespace, testStore(stateDir, SessionRecordRegistration()))
	if err != nil {
		t.Fatal(err)
	}
	_, err = resources.Get(t.Context(), SessionResource("a-valid", &Record{}).Metadata())
	if err == nil {
		_ = backing.Close()
		t.Fatal("loaded namespace containing an ambiguous later placement")
	}
	if err := backing.Close(); err != nil {
		t.Fatal(err)
	}
	if persisted := readUnvalidatedCOSIRecord(t, stateDir, "a-valid"); !proto.Equal(persisted, valid) {
		t.Fatalf("earlier valid upgrade was written before the later invalid record: %v; want %v", persisted, valid)
	}
}

func nestedEnvironment(name, uid string) []byte {
	nested := appendStringField(nil, 1, name)
	return appendStringField(nested, 2, uid)
}

func appendStringField(wire []byte, number protowire.Number, value string) []byte {
	return protowire.AppendString(protowire.AppendTag(wire, number, protowire.BytesType), value)
}

func legacyEnvironmentPlacement(name, uid string) []byte {
	return placementField(nestedEnvironment(name, uid))
}

func placementField(nested []byte) []byte {
	return protowire.AppendBytes(protowire.AppendTag(nil, 1, protowire.BytesType), nested)
}

func seedCOSIRecord(t *testing.T, stateDir, id string, record *Record) {
	t.Helper()
	allowLegacy := func(resource.Resource) error { return nil }
	registration := cosistate.Registration{Type: SessionRecordType, Validate: allowLegacy}
	resources, backing, err := cosistate.Open(lifecycle.Namespace, testStore(stateDir, registration))
	if err != nil {
		t.Fatal(err)
	}
	if err := resources.Create(t.Context(), SessionResource(id, record), state.WithCreateOwner(lifecycle.EnvironmentOwner)); err != nil {
		_ = backing.Close()
		t.Fatal(err)
	}
	if err := backing.Close(); err != nil {
		t.Fatal(err)
	}
}

func readUnvalidatedCOSIRecord(t *testing.T, stateDir, id string) *Record {
	t.Helper()
	allowLegacy := func(resource.Resource) error { return nil }
	registration := cosistate.Registration{Type: SessionRecordType, Validate: allowLegacy}
	resources, backing, err := cosistate.Open(lifecycle.Namespace, testStore(stateDir, registration))
	if err != nil {
		t.Fatal(err)
	}
	defer backing.Close()
	value, err := resources.Get(t.Context(), SessionResource(id, &Record{}).Metadata())
	if err != nil {
		t.Fatal(err)
	}
	return proto.CloneOf(value.(*SessionRecord).TypedSpec().Value)
}

func TestSessionFieldUpdateDoesNotCreateRecord(t *testing.T) {
	resources := state.WrapCore(inmem.NewState())
	store, err := NewStore(t.TempDir(), resources)
	if err != nil {
		t.Fatal(err)
	}
	var storageErr *StorageError
	if err := store.UpdateNativeSessionID("missing", "native"); !errors.As(err, &storageErr) || !state.IsNotFoundError(err) {
		t.Fatalf("missing update = %v, want storage not-found error", err)
	}
	if exists, err := store.Exists("missing"); err != nil || exists {
		t.Fatalf("missing record created: exists=%t, err=%v", exists, err)
	}
}

func TestIngressAcknowledgementsUsePersistentCOSIAndIgnoreLegacyJSON(t *testing.T) {
	root := t.TempDir()
	sessionsRoot := filepath.Join(root, "sessions")
	legacyDirectory := filepath.Join(sessionsRoot, "session-1")
	if err := os.MkdirAll(legacyDirectory, 0o700); err != nil {
		t.Fatal(err)
	}
	legacyJSON := []byte(`{"cursor":777,"sealed":true}`)
	legacyPath := filepath.Join(legacyDirectory, "acknowledgement.json")
	if err := os.WriteFile(legacyPath, legacyJSON, 0o600); err != nil {
		t.Fatal(err)
	}
	stateDir := filepath.Join(root, "state")
	if err := os.Mkdir(stateDir, 0o700); err != nil {
		t.Fatal(err)
	}

	resources, backing, err := cosistate.Open(lifecycle.Namespace, testStore(stateDir, SessionRecordRegistration(), IngressAckRegistration()))
	if err != nil {
		t.Fatal(err)
	}
	store, err := NewStore(sessionsRoot, resources)
	if err != nil {
		t.Fatal(err)
	}
	if ack, err := store.ReadAcknowledgement("session-1"); err != nil || ack != nil {
		t.Fatalf("legacy file acknowledgement = %+v, err=%v; want no COSI state", ack, err)
	}
	sealed := Acknowledgement{Cursor: 12, Sealed: true}
	if err := store.WriteAcknowledgement("session-1", sealed); err != nil {
		t.Fatal(err)
	}
	if err := backing.Close(); err != nil {
		t.Fatal(err)
	}

	reopened, reopenedBacking, err := cosistate.Open(lifecycle.Namespace, testStore(stateDir, SessionRecordRegistration(), IngressAckRegistration()))
	if err != nil {
		t.Fatal(err)
	}
	reopenedStore, err := NewStore(sessionsRoot, reopened)
	if err != nil {
		t.Fatal(err)
	}
	got, err := reopenedStore.ReadAcknowledgement("session-1")
	if err != nil || got == nil || *got != sealed {
		t.Fatalf("reopened sealed COSI acknowledgement = %+v, err=%v; want %+v", got, err, sealed)
	}
	unsealed := sealed
	unsealed.Sealed = false
	if err := reopenedStore.WriteAcknowledgement("session-1", unsealed); err != nil {
		t.Fatal(err)
	}
	if err := reopenedBacking.Close(); err != nil {
		t.Fatal(err)
	}

	reopenedAgain, reopenedAgainBacking, err := cosistate.Open(lifecycle.Namespace, testStore(stateDir, SessionRecordRegistration(), IngressAckRegistration()))
	if err != nil {
		t.Fatal(err)
	}
	defer reopenedAgainBacking.Close()
	unsealedStore, err := NewStore(sessionsRoot, reopenedAgain)
	if err != nil {
		t.Fatal(err)
	}
	got, err = unsealedStore.ReadAcknowledgement("session-1")
	if err != nil || got == nil || *got != unsealed {
		t.Fatalf("reopened unsealed COSI acknowledgement = %+v, err=%v; want %+v", got, err, unsealed)
	}
	if got, err := os.ReadFile(legacyPath); err != nil || !bytes.Equal(got, legacyJSON) {
		t.Fatalf("legacy file changed: %q, err=%v", got, err)
	}
}

func testStore(dir string, registrations ...cosistate.Registration) cosistate.Store {
	return cosistate.Store{Path: filepath.Join(dir, cosistate.SessionStoreFile), Registrations: registrations}
}
