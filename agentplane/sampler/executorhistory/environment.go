// Package executorhistory reads the Environment from recorded Sampler execution evidence.
package executorhistory

import (
	"encoding/json"
	"log/slog"

	"github.com/agentydragon/ducktape/agentplane/canonicaluuid"
	eventpb "github.com/agentydragon/ducktape/agentplane/proto/event"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/executorintent"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/intentrecord"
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

// IsToolDispatch identifies the fragments of a recorded Code Mode tool request.
func IsToolDispatch(record *eventpb.BoundaryRecord) bool {
	return record.GetBoundary() == "tool" && record.GetDirection() == "dispatch" &&
		record.GetMediaType() == "application/x-protobuf; messageType="+string((&intentrecord.ToolRequest{}).ProtoReflect().Descriptor().FullName())
}

// ProcessToolEnvironment returns the exact requested UID from a complete processes tool
// intent. Dispatch evidence records an attempt, even when its outcome is unknown.
func ProcessToolEnvironment(payload []byte) uuid.UUID {
	request := new(intentrecord.ToolRequest)
	if err := proto.Unmarshal(payload, request); err != nil {
		slog.Warn("cannot decode Sampler tool intent in History", "error", err)
		return uuid.Nil
	}
	// ProcessService is exposed under the processes group. Code Mode RPC tools
	// wrap the method's ProtoJSON request in the outer arguments field.
	if request.GetToolNamespace() != "processes" {
		return uuid.Nil
	}
	var input struct {
		Arguments map[string]json.RawMessage `json:"arguments"`
	}
	if err := json.Unmarshal(request.GetInput(), &input); err != nil {
		return uuid.Nil
	}
	raw, protoName := input.Arguments["environment_uid"]
	if alternate, jsonName := input.Arguments["environmentUid"]; jsonName {
		if protoName {
			return uuid.Nil
		}
		raw = alternate
	}
	var value string
	if err := json.Unmarshal(raw, &value); err != nil {
		return uuid.Nil
	}
	if uid, err := canonicaluuid.ParseCanonical(value); err == nil {
		return uid
	}
	return uuid.Nil
}
