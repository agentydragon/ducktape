package journal

import (
	"errors"
	"fmt"

	eventlogpb "github.com/agentydragon/ducktape/agentplane/proto/event_log"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
)

// splitEvent keeps the envelope and its unknown fields as a protobuf, but
// stores the selected observation separately, keyed by its wire field number.
func splitEvent(entry *eventlogpb.EventEntry) (int64, []byte, []byte, error) {
	if entry.GetEvent() == nil {
		return 0, nil, nil, errors.New("event entry has no event")
	}
	message := entry.GetEvent().ProtoReflect()
	field := message.WhichOneof(message.Descriptor().Oneofs().ByName("observation"))
	if field == nil {
		return 0, nil, nil, errors.New("event entry has no known observation")
	}
	details, err := proto.Marshal(message.Get(field).Message().Interface())
	if err != nil {
		return 0, nil, nil, err
	}
	if details == nil {
		details = []byte{}
	}
	envelope := proto.Clone(entry).(*eventlogpb.EventEntry)
	envelope.GetEvent().ProtoReflect().Clear(field)
	metadata, err := proto.Marshal(envelope)
	if err != nil {
		return 0, nil, nil, err
	}
	return int64(field.Number()), metadata, details, nil
}

func joinEvent(kind int64, metadata, details []byte) (*eventlogpb.EventEntry, error) {
	entry := &eventlogpb.EventEntry{}
	if err := proto.Unmarshal(metadata, entry); err != nil {
		return nil, err
	}
	if entry.GetEvent() == nil {
		return nil, errors.New("event metadata has no event")
	}
	message := entry.GetEvent().ProtoReflect()
	oneof := message.Descriptor().Oneofs().ByName("observation")
	field := message.Descriptor().Fields().ByNumber(protoreflect.FieldNumber(kind))
	if field == nil || field.ContainingOneof() != oneof || field.Message() == nil || message.WhichOneof(oneof) != nil {
		return nil, fmt.Errorf("invalid stored event kind %d", kind)
	}
	value := message.NewField(field).Message()
	if err := proto.Unmarshal(details, value.Interface()); err != nil {
		return nil, err
	}
	message.Set(field, protoreflect.ValueOfMessage(value))
	return entry, nil
}

func decodeStoredEvent(kind, seconds, nanos int64, metadata, details []byte, sourceID string, cursor uint64) (*eventlogpb.EventEntry, error) {
	entry, err := joinEvent(kind, metadata, details)
	if err != nil {
		return nil, err
	}
	if entry.GetCursor() != cursor || entry.GetOrigin().GetSourceId() != sourceID || entry.GetOrigin().GetSequence() != cursor {
		return nil, errors.New("invalid stored Environment Runtime EventEntry origin or cursor")
	}
	if entry.GetEvent().GetAt() == nil || seconds != entry.GetEvent().GetAt().GetSeconds() || nanos != int64(entry.GetEvent().GetAt().GetNanos()) {
		return nil, errors.New("stored Environment Runtime EventEntry timestamp does not match metadata")
	}
	return entry, nil
}
