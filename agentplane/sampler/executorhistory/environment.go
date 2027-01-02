// Package executorhistory reads the Environment from recorded Sampler executor intent evidence.
package executorhistory

import (
	"github.com/agentydragon/ducktape/agentplane/canonicaluuid"
	eventpb "github.com/agentydragon/ducktape/agentplane/proto/event"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/executorintent"
	"google.golang.org/protobuf/proto"
)

// RequestedEnvironment returns the exact Environment requested by an executor OpenSession
// intent. The request only carries routing and execution identifiers, so it fits in one
// boundary record. Other executor RPCs refer to the resulting execution session.
func RequestedEnvironment(record *eventpb.BoundaryRecord) string {
	if record.GetBoundary() != "executor" || record.GetDirection() != "dispatch" ||
		record.GetFragmentCount() != 1 || record.GetFragmentIndex() != 0 {
		return ""
	}
	request := new(executorintent.Request)
	if record.GetMediaType() != "application/x-protobuf; messageType="+string(request.ProtoReflect().Descriptor().FullName()) {
		return ""
	}
	if err := proto.Unmarshal(record.GetPayload(), request); err != nil {
		return ""
	}
	if uid := request.GetOpenSession().GetEnvironmentUid(); canonicaluuid.Valid(uid) {
		return uid
	}
	return ""
}
