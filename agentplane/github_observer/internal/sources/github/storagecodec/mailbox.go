package storagecodec

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/agentydragon/ducktape/agentplane/github_observer/storagepb"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
)

// Mailbox renders a stable event under a Dispatcher key. ProtoJSON alone
// quotes 64-bit IDs and varies whitespace between builds. Preserve the old
// encoding/json HTML escaping, numeric IDs and struct (or fact map) order.
func Mailbox(m proto.Message) ([]byte, error) {
	_, fact := m.(*storagepb.Fact)
	_, branch := m.(*storagepb.BranchHead)
	data, err := (protojson.MarshalOptions{UseProtoNames: fact, EmitUnpopulated: branch}).Marshal(m)
	if err != nil {
		return nil, err
	}
	return object(data, m.ProtoReflect().Descriptor(), fact)
}

func object(data []byte, desc protoreflect.MessageDescriptor, fact bool) ([]byte, error) {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		return nil, err
	}
	var out bytes.Buffer
	out.WriteByte('{')
	for i := 0; i < desc.Fields().Len(); i++ {
		field := desc.Fields().Get(i)
		key := field.JSONName()
		if fact {
			key = string(field.Name())
		}
		raw, ok := fields[key]
		if !ok {
			continue
		}
		switch {
		case field.Kind() == protoreflect.Int64Kind:
			// A ProtoJSON int64 is always a quoted decimal, never a float.
			raw = raw[1 : len(raw)-1]
		case field.Message() != nil && field.Message().ParentFile() == desc.ParentFile():
			if field.IsList() {
				var items []json.RawMessage
				if err := json.Unmarshal(raw, &items); err != nil {
					return nil, err
				}
				for j, item := range items {
					encoded, err := object(item, field.Message(), fact)
					if err != nil {
						return nil, err
					}
					items[j] = encoded
				}
				encoded, err := json.Marshal(items)
				if err != nil {
					return nil, err
				}
				raw = encoded
			} else {
				encoded, err := object(raw, field.Message(), fact)
				if err != nil {
					return nil, err
				}
				raw = encoded
			}
		}
		if fact {
			fields[key] = raw
			continue
		}
		if out.Len() > 1 {
			out.WriteByte(',')
		}
		out.WriteString(strconv.Quote(key))
		out.WriteByte(':')
		out.Write(raw)
	}
	if fact {
		return json.Marshal(fields)
	}
	out.WriteByte('}')
	return json.Marshal(json.RawMessage(out.Bytes()))
}

func observationValue(m *storagepb.Observation) (proto.Message, error) {
	switch v := m.Value.(type) {
	case *storagepb.Observation_CheckRun:
		return v.CheckRun, nil
	case *storagepb.Observation_CommitStatus:
		return v.CommitStatus, nil
	case *storagepb.Observation_Review:
		return v.Review, nil
	case *storagepb.Observation_Lifecycle:
		return v.Lifecycle, nil
	case *storagepb.Observation_Comment:
		return v.Comment, nil
	case *storagepb.Observation_Mergeability:
		return v.Mergeability, nil
	default:
		return nil, errors.New("missing GitHub observation")
	}
}

// EncodeObservation returns both forms during the mixed-image roll.
func EncodeObservation(m *storagepb.Observation) ([]byte, []byte, error) {
	value, err := observationValue(m)
	if err != nil {
		return nil, nil, err
	}
	payload, err := Mailbox(value)
	if err != nil {
		return nil, nil, err
	}
	wire, err := proto.Marshal(m)
	return wire, payload, err
}

// CLEANUP(added 2026-12-31): remove JSON-only reads and writes once all
// replicas write protos and the overlap and delivery backfills have drained.
func ReadObservation(wire, legacy []byte) ([]byte, error) {
	if wire == nil {
		return legacy, nil
	}
	var m storagepb.Observation
	if err := proto.Unmarshal(wire, &m); err != nil {
		return nil, err
	}
	if m.Replay != nil {
		return m.Replay, nil
	}
	value, err := observationValue(&m)
	if err != nil {
		return nil, err
	}
	return Mailbox(value)
}

func MigrateObservation(event string, legacy []byte) ([]byte, error) {
	var m storagepb.Observation
	switch event {
	case "check_run":
		m.Value = &storagepb.Observation_CheckRun{CheckRun: &storagepb.CheckRun{}}
	case "status":
		m.Value = &storagepb.Observation_CommitStatus{CommitStatus: &storagepb.CommitStatus{}}
	case "pull_request":
		m.Value = &storagepb.Observation_Lifecycle{Lifecycle: &storagepb.Lifecycle{}}
	case "pull_request_review":
		m.Value = &storagepb.Observation_Review{Review: &storagepb.Review{}}
	case "issue_comment", "pull_request_review_comment":
		m.Value = &storagepb.Observation_Comment{Comment: &storagepb.Comment{}}
	case "mergeability":
		m.Value = &storagepb.Observation_Mergeability{Mergeability: &storagepb.Mergeability{}}
	default:
		return nil, fmt.Errorf("unknown GitHub observation event %q", event)
	}
	value, err := observationValue(&m)
	if err != nil {
		return nil, err
	}
	if err := (protojson.UnmarshalOptions{DiscardUnknown: true}).Unmarshal(legacy, value); err != nil {
		return nil, err
	}
	rendered, err := Mailbox(value)
	if err != nil {
		return nil, err
	}
	if !bytes.Equal(rendered, legacy) {
		m.Replay = legacy
	}
	return proto.Marshal(&m)
}

// UpdatedAt follows the event's own object, never an incidental related PR.
func UpdatedAt(event string, f *storagepb.Fact) *time.Time {
	var raw string
	switch event {
	case "pull_request":
		raw = f.GetPullRequest().GetUpdatedAt()
	case "issue_comment", "pull_request_review_comment":
		raw = f.GetComment().GetUpdatedAt()
	case "issues":
		raw = f.GetIssue().GetUpdatedAt()
	case "check_run":
		raw = f.GetCheckRun().GetUpdatedAt()
	case "check_suite":
		raw = f.GetCheckSuite().GetUpdatedAt()
	case "workflow_run":
		raw = f.GetWorkflowRun().GetUpdatedAt()
	case "status":
		raw = f.GetUpdatedAt()
	}
	at, err := time.Parse(time.RFC3339Nano, raw)
	if err != nil {
		return nil
	}
	return &at
}

func EncodeFact(payload []byte) (*storagepb.Fact, []byte, error) {
	f := &storagepb.Fact{}
	stored := &storagepb.StoredFact{Fact: f}
	if err := (protojson.UnmarshalOptions{DiscardUnknown: true}).Unmarshal(payload, f); err != nil {
		// PostgreSQL json and the projector preserve unpaired surrogate
		// escapes. Decode them as Go strings only for typed fields; the
		// immutable mailbox bytes below retain the original escape.
		var obj map[string]any
		decoder := json.NewDecoder(bytes.NewReader(payload))
		decoder.UseNumber()
		if decodeErr := decoder.Decode(&obj); decodeErr != nil {
			return nil, nil, decodeErr
		}
		normalized, marshalErr := json.Marshal(obj)
		if marshalErr != nil {
			return nil, nil, marshalErr
		}
		if decodeErr := (protojson.UnmarshalOptions{DiscardUnknown: true}).Unmarshal(normalized, f); decodeErr != nil {
			return nil, nil, decodeErr
		}
	}
	rendered, err := Mailbox(f)
	if err != nil {
		return nil, nil, err
	}
	if !bytes.Equal(payload, rendered) {
		stored.Replay = payload
	}
	wire, err := proto.Marshal(stored)
	return f, wire, err
}

func ReadFact(wire, legacy []byte) ([]byte, error) {
	if wire == nil {
		return legacy, nil
	}
	var m storagepb.StoredFact
	if err := proto.Unmarshal(wire, &m); err != nil {
		return nil, err
	}
	if m.Replay != nil {
		return m.Replay, nil
	}
	if m.Fact == nil {
		return nil, errors.New("missing GitHub fact")
	}
	return Mailbox(m.Fact)
}
