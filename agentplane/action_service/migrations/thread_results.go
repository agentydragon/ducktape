package migrations

import (
	"bytes"
	"encoding/json"
	"reflect"

	"github.com/agentydragon/ducktape/agentplane/action_service/actionresult"
	"github.com/agentydragon/ducktape/agentplane/thread_service/api/threads/threadspb"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
)

func threadResponse(method string) proto.Message {
	switch method {
	case "read_thread":
		return &threadspb.ReadThreadResponse{}
	case "read_message":
		return &threadspb.ReadThreadMessageResponse{}
	case "post_message":
		return &threadspb.PostThreadMessageResponse{}
	case "edit_message":
		return &threadspb.EditThreadMessageResponse{}
	default:
		return nil
	}
}

// Strict protobuf parsing rejects duplicate keys and unknown fields. Check the
// presented result too: protobuf equality alone misses renamed or omitted keys.
func verifiedReply(raw []byte, message proto.Message) []byte {
	if message == nil || protojson.Unmarshal(raw, message) != nil {
		return nil
	}
	wire, err := (actionresult.RPCResult{Message: message}).Binary()
	if err != nil {
		return nil
	}
	rendered, err := actionresult.RenderRPCResult(wire, "")
	if err != nil {
		return nil
	}
	var before, after any
	decode := func(input []byte, dest *any) bool {
		decoder := json.NewDecoder(bytes.NewReader(input))
		decoder.UseNumber()
		return decoder.Decode(dest) == nil
	}
	if decode(raw, &before) && decode(rendered, &after) && reflect.DeepEqual(before, after) {
		return wire
	}
	return nil
}
