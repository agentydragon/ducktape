// Package executorhistory reads the Environment from recorded Sampler executor intent evidence.
package executorhistory

import (
	"log/slog"

	"github.com/agentydragon/ducktape/agentplane/canonicaluuid"
	eventpb "github.com/agentydragon/ducktape/agentplane/proto/event"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/executorintent"
	"github.com/google/uuid"
	"google.golang.org/protobuf/proto"
)

// RequestedEnvironment returns the exact Environment requested by an executor OpenSession
// intent. The request only carries routing and execution identifiers, so it fits in one
// boundary record. Other executor RPCs refer to the resulting execution session.
func RequestedEnvironment(record *eventpb.BoundaryRecord) uuid.UUID {
	if record.GetBoundary() != "executor" || record.GetDirection() != "dispatch" ||
		record.GetFragmentCount() != 1 || record.GetFragmentIndex() != 0 {
		return uuid.Nil
	}
	request := new(executorintent.Request)
	if record.GetMediaType() != "application/x-protobuf; messageType="+string(request.ProtoReflect().Descriptor().FullName()) {
		return uuid.Nil
	}
	if err := proto.Unmarshal(record.GetPayload(), request); err != nil {
		slog.Warn("cannot decode Sampler executor intent in History", "error", err)
		return uuid.Nil
	}
	if uid, err := canonicaluuid.ParseCanonical(request.GetOpenSession().GetEnvironmentUid()); err == nil {
		return uid
	}
	return uuid.Nil
}
