package actionresult

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/google/uuid"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/types/known/anypb"

	pb "github.com/agentydragon/ducktape/agentplane/action_service/api/contracts/action_servicepb"
	"github.com/agentydragon/ducktape/agentplane/canonicaluuid"
)

// Decoder reads Action Service fields for MCP results and receipts.
// Check Err before returning a view. The first invalid field fails the call.
type Decoder struct {
	err error
}

func (d *Decoder) Err() error { return d.err }

func (d *Decoder) Fail(format string, args ...any) {
	if d.err == nil {
		d.err = fmt.Errorf(format, args...)
	}
}

// Enum renders a protobuf name without its prefix, in lower case.
func (d *Decoder) Enum(value protoreflect.Enum, prefix string) string {
	name, ok := strings.CutPrefix(fmt.Sprint(value), prefix)
	if value.Number() == 0 || !ok {
		d.Fail("core answered %s%v, outside the contract", prefix, value)
		return ""
	}
	return strings.ToLower(name)
}

func (d *Decoder) UUID(text string) uuid.UUID {
	id, err := canonicaluuid.Parse(text)
	if err != nil {
		d.Fail("core answered id %q: %w", text, err)
	}
	return id
}

// ExecutionError preserves the stored ProtoJSON shape. A missing error marshals as null.
func (d *Decoder) ExecutionError(from *pb.ExecutionError) json.RawMessage {
	if from == nil {
		return nil
	}
	encoded, err := protojson.Marshal(from)
	if err != nil {
		d.Fail("core answered an execution error that does not marshal: %w", err)
	}
	return encoded
}

func (d *Decoder) State(state pb.ActionState) string {
	return d.Enum(state, "ACTION_STATE_")
}

// RPCResult retains the backend message until the Action response is presented.
// Field is empty for a bare response and names the wrapper for a composite result.
type RPCResult struct {
	Message proto.Message
	Field   string
}

func (r RPCResult) MarshalJSON() ([]byte, error) {
	encoded, err := protojson.MarshalOptions{UseProtoNames: true}.Marshal(r.Message)
	if err != nil || r.Field == "" {
		return encoded, err
	}
	return json.Marshal(map[string]json.RawMessage{r.Field: encoded})
}

func (r RPCResult) Binary() ([]byte, error) {
	value, err := anypb.New(r.Message)
	if err != nil {
		return nil, err
	}
	return proto.Marshal(value)
}

// RenderRPCResult resolves only generated message types linked into the service.
func RenderRPCResult(data []byte, field string) (json.RawMessage, error) {
	var value anypb.Any
	if err := proto.Unmarshal(data, &value); err != nil {
		return nil, err
	}
	message, err := value.UnmarshalNew()
	if err != nil {
		return nil, err
	}
	return RPCResult{Message: message, Field: field}.MarshalJSON()
}
