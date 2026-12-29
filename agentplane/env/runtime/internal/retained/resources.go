package retained

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"unicode/utf8"

	"github.com/agentydragon/ducktape/agentplane/canonicaluuid"
	"github.com/agentydragon/ducktape/agentplane/env/runtime/internal/cosistate"
	persistencepb "github.com/agentydragon/ducktape/agentplane/env/runtime/internal/cosistate/persistentpb"
	"github.com/agentydragon/ducktape/agentplane/env/runtime/internal/lifecycle"
	sessionpb "github.com/agentydragon/ducktape/agentplane/proto/session"
	"github.com/agentydragon/ducktape/agentplane/proto/sessionplacement"
	"github.com/cosi-project/runtime/pkg/controller"
	"github.com/cosi-project/runtime/pkg/resource"
	"github.com/cosi-project/runtime/pkg/resource/meta/spec"
	resourcepb "github.com/cosi-project/runtime/pkg/resource/protobuf"
	"github.com/cosi-project/runtime/pkg/resource/typed"
	"github.com/cosi-project/runtime/pkg/safe"
	"github.com/cosi-project/runtime/pkg/state"
	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/proto"
)

const (
	SessionRecordType = "SessionRecords.agentplane"
	IngressAckType    = "IngressAcks.agentplane"
)

type sessionRecordExtension struct{}

func (sessionRecordExtension) ResourceDefinition() spec.ResourceDefinitionSpec {
	return spec.ResourceDefinitionSpec{Type: SessionRecordType, DefaultNamespace: lifecycle.Namespace}
}

type (
	sessionSpec   = resourcepb.ResourceSpec[persistencepb.SessionRecordSpec, *persistencepb.SessionRecordSpec]
	SessionRecord = typed.Resource[sessionSpec, sessionRecordExtension]
)

type ingressAckExtension struct{}

func (ingressAckExtension) ResourceDefinition() spec.ResourceDefinitionSpec {
	return spec.ResourceDefinitionSpec{Type: IngressAckType, DefaultNamespace: lifecycle.Namespace}
}

type (
	acknowledgementSpec = resourcepb.ResourceSpec[persistencepb.IngressAckSpec, *persistencepb.IngressAckSpec]
	IngressAckResource  = typed.Resource[acknowledgementSpec, ingressAckExtension]
)

func init() {
	if err := resourcepb.RegisterResource(SessionRecordType, &SessionRecord{}); err != nil {
		panic(err)
	}
	if err := resourcepb.RegisterResource(IngressAckType, &IngressAckResource{}); err != nil {
		panic(err)
	}
}

// StorageError identifies a failed retained resource operation so native frame
// handling does not treat a durable write failure as a translation error.
type StorageError struct{ Err error }

func (e *StorageError) Error() string { return "Session record storage: " + e.Err.Error() }
func (e *StorageError) Unwrap() error { return e.Err }

func SessionRecordRegistration() cosistate.Registration {
	return cosistate.Registration{Type: SessionRecordType, Validate: validateSessionResource, Upgrade: upgradeSessionPlacement}
}

// upgradeSessionPlacement is the only Runtime reader for the retired nested
// placement encoding. It runs before COSI validates a restored durable record.
func upgradeSessionPlacement(value resource.Resource) (resource.Resource, bool, error) {
	entry, ok := value.(*SessionRecord)
	if !ok || entry.TypedSpec().Value == nil || entry.TypedSpec().Value.Placement == nil {
		return nil, false, errors.New("missing persisted native Session placement")
	}
	placement := entry.TypedSpec().Value.Placement
	unknown := placement.ProtoReflect().GetUnknown()
	var nested []byte
	var unrelated []byte
	seenNested := false
	for len(unknown) > 0 {
		number, wireType, n := protowire.ConsumeField(unknown)
		if n < 0 {
			return nil, false, errors.New("malformed persisted placement fields")
		}
		if number != 1 {
			unrelated = append(unrelated, unknown[:n]...)
			unknown = unknown[n:]
			continue
		}
		if wireType != protowire.BytesType || seenNested {
			return nil, false, errors.New("ambiguous persisted nested placement")
		}
		seenNested = true
		_, _, tagLength := protowire.ConsumeTag(unknown)
		if tagLength < 0 {
			return nil, false, errors.New("malformed persisted nested placement")
		}
		value, size := protowire.ConsumeBytes(unknown[tagLength:n])
		if size < 0 || tagLength+size != n {
			return nil, false, errors.New("malformed persisted nested placement")
		}
		nested = value
		unknown = unknown[n:]
	}
	if !seenNested {
		return value, false, nil
	}
	if placement.GetEnvironmentUid() != "" {
		return nil, false, errors.New("persisted placement mixes nested and direct environment UIDs")
	}
	uid, err := legacyEnvironmentUID(nested)
	if err != nil {
		return nil, false, err
	}

	upgraded := value.DeepCopy().(*SessionRecord)
	upgraded.TypedSpec().Value.Placement.EnvironmentUid = uid
	upgraded.TypedSpec().Value.Placement.ProtoReflect().SetUnknown(unrelated)
	return upgraded, true, nil
}

// legacyEnvironmentUID accepts only the complete pre-upgrade ExactEnvironment
// with its name and canonical UID. Unknown nested fields cannot be discarded.
func legacyEnvironmentUID(wire []byte) (string, error) {
	var uid string
	seenName, seenUID := false, false
	for len(wire) > 0 {
		number, wireType, n := protowire.ConsumeField(wire)
		if n < 0 || (number != 1 && number != 2) || wireType != protowire.BytesType {
			return "", errors.New("malformed persisted nested environment identity")
		}
		_, _, tagLength := protowire.ConsumeTag(wire)
		if tagLength < 0 {
			return "", errors.New("malformed persisted nested environment identity")
		}
		field, size := protowire.ConsumeBytes(wire[tagLength:n])
		if size < 0 || tagLength+size != n || !utf8.Valid(field) || len(field) == 0 {
			return "", errors.New("malformed persisted nested environment identity")
		}
		switch number {
		case 1:
			if seenName {
				return "", errors.New("duplicate persisted environment name")
			}
			seenName = true
		case 2:
			if seenUID {
				return "", errors.New("duplicate persisted environment UID")
			}
			seenUID, uid = true, string(field)
		}
		wire = wire[n:]
	}
	if !seenName || !seenUID || !canonicaluuid.Valid(uid) {
		return "", errors.New("persisted nested environment identity is incomplete")
	}
	return uid, nil
}

func IngressAckRegistration() cosistate.Registration {
	return cosistate.Registration{Type: IngressAckType, Validate: validateAcknowledgementResource}
}

func AcknowledgementResource(id string, acknowledgement Acknowledgement) *IngressAckResource {
	return typed.NewResource[acknowledgementSpec, ingressAckExtension](resource.NewMetadata(lifecycle.Namespace, IngressAckType, id, resource.VersionUndefined),
		resourcepb.NewResourceSpec(&persistencepb.IngressAckSpec{Cursor: acknowledgement.Cursor, Sealed: acknowledgement.Sealed}))
}

func validateAcknowledgementResource(value resource.Resource) error {
	entry, ok := value.(*IngressAckResource)
	if !ok || entry.Metadata().Namespace() != lifecycle.Namespace || entry.Metadata().Type() != IngressAckType || entry.Metadata().Owner() != lifecycle.EnvironmentOwner || entry.TypedSpec().Value == nil {
		return fmt.Errorf("unexpected ingress acknowledgement resource %T", value)
	}
	_, err := ValidateSessionID(entry.Metadata().ID())
	return err
}

func ReadAcknowledgement(ctx context.Context, reader controller.Reader, id string) (Acknowledgement, bool, error) {
	if _, err := ValidateSessionID(id); err != nil {
		return Acknowledgement{}, false, err
	}
	value, err := safe.ReaderGet[*IngressAckResource](ctx, reader, AcknowledgementResource(id, Acknowledgement{}).Metadata())
	if state.IsNotFoundError(err) {
		return Acknowledgement{}, false, nil
	}
	if err != nil {
		return Acknowledgement{}, false, err
	}
	if err := validateAcknowledgementResource(value); err != nil {
		return Acknowledgement{}, false, err
	}
	return Acknowledgement{Cursor: value.TypedSpec().Value.Cursor, Sealed: value.TypedSpec().Value.Sealed}, true, nil
}

func SessionResource(id string, record *Record) *SessionRecord {
	return typed.NewResource[sessionSpec, sessionRecordExtension](resource.NewMetadata(lifecycle.Namespace, SessionRecordType, id, resource.VersionUndefined),
		resourcepb.NewResourceSpec(proto.CloneOf(record)))
}

func validateSessionResource(value resource.Resource) error {
	entry, ok := value.(*SessionRecord)
	if !ok || entry.Metadata().Namespace() != lifecycle.Namespace || entry.Metadata().Type() != SessionRecordType || entry.Metadata().Owner() != lifecycle.EnvironmentOwner {
		return fmt.Errorf("unexpected Session resource %T", value)
	}
	if _, err := ValidateSessionID(entry.Metadata().ID()); err != nil {
		return err
	}
	return validateRecord(entry.TypedSpec().Value)
}

func validateRecord(r *Record) error {
	if r == nil {
		return errors.New("missing persisted Session record")
	}
	if r.GetPlacement().GetHarness() != sessionpb.Harness_HARNESS_CLAUDE && r.GetPlacement().GetHarness() != sessionpb.Harness_HARNESS_CODEX {
		return fmt.Errorf("invalid persisted native harness value %d", r.GetPlacement().GetHarness())
	}
	if sessionplacement.TargetUID(Placement(r)) == "" {
		return errors.New("persisted native environment identity is incomplete")
	}
	if r.TotalContextBudgetTokens != nil {
		budget := *r.TotalContextBudgetTokens
		if budget <= 0 {
			return errors.New("total context budget must be positive")
		}
		if int64(int(budget)) != budget {
			return errors.New("persisted context budget overflows int")
		}
	}
	if i := r.ExecutionIdentity; i != nil && (i.GetName() == "" || i.GetUid() == "") {
		return errors.New("invalid persisted execution identity")
	}
	return nil
}

func (s *Store) SessionIDs() ([]string, error) {
	if s.state == nil {
		return nil, errors.New("Session COSI state is required")
	}
	values, err := s.state.List(context.Background(), resource.NewMetadata(lifecycle.Namespace, SessionRecordType, "", resource.VersionUndefined))
	if err != nil {
		return nil, err
	}
	ids := make([]string, 0, len(values.Items))
	for _, value := range values.Items {
		ids = append(ids, value.Metadata().ID())
	}
	sort.Strings(ids)
	return ids, nil
}

func (s *Store) Exists(id string) (bool, error) {
	_, err := s.Read(id)
	if state.IsNotFoundError(err) {
		return false, nil
	}
	return err == nil, err
}

func (s *Store) Read(id string) (*Record, error) {
	if s.state == nil {
		return nil, errors.New("Session COSI state is required")
	}
	if _, err := ValidateSessionID(id); err != nil {
		return nil, err
	}
	value, err := safe.StateGet[*SessionRecord](context.Background(), s.state, SessionResource(id, &Record{}).Metadata())
	if err != nil {
		return nil, err
	}
	record := value.TypedSpec().Value
	if err := validateRecord(record); err != nil {
		return nil, err
	}
	if err := s.checkStore(record); err != nil {
		return nil, err
	}
	return proto.CloneOf(record), nil
}

func (s *Store) checkStore(record *Record) error {
	if uid := record.GetHarnessStoreUid(); uid != "" && uid != s.harnessStoreUID {
		return errors.New("Session requires its original HarnessStore Volume")
	}
	return nil
}

func (s *Store) Write(id string, record *Record) error {
	if s.state == nil {
		return errors.New("Session COSI state is required")
	}
	if err := validateRecord(record); err != nil {
		return err
	}
	if err := s.checkStore(record); err != nil {
		return err
	}
	record = proto.CloneOf(record)
	record.HarnessStoreUid = s.harnessStoreUID
	directory, err := s.Directory(id)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := EnsureDirectory(directory); err != nil {
		return err
	}
	return safe.StateModify(context.Background(), s.state, SessionResource(id, record), func(value *SessionRecord) error {
		value.TypedSpec().Value = proto.CloneOf(record)
		return nil
	}, state.WithUpdateOwner(lifecycle.EnvironmentOwner))
}

func (s *Store) update(id string, change func(*Record)) error {
	if s.state == nil {
		return &StorageError{Err: errors.New("Session COSI state is required")}
	}
	if _, err := ValidateSessionID(id); err != nil {
		return err
	}
	_, err := safe.StateUpdateWithConflicts(context.Background(), s.state, SessionResource(id, &Record{}).Metadata(), func(value *SessionRecord) error {
		if err := validateRecord(value.TypedSpec().Value); err != nil {
			return err
		}
		if err := s.checkStore(value.TypedSpec().Value); err != nil {
			return err
		}
		record := proto.CloneOf(value.TypedSpec().Value)
		change(record)
		if err := validateRecord(record); err != nil {
			return err
		}
		value.TypedSpec().Value = record
		return nil
	}, state.WithUpdateOwner(lifecycle.EnvironmentOwner))
	if err != nil {
		return &StorageError{Err: err}
	}
	return nil
}

func (s *Store) FenceAdmission(id string) error {
	return s.update(id, func(record *Record) { record.AdmissionFenced = true })
}

func (s *Store) UpdateNativeSessionID(id, native string) error {
	return s.update(id, func(record *Record) { record.NativeSessionId = &native })
}
