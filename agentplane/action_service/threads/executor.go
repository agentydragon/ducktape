// Package threads exposes authored messages under the admitted caller Identity.
package threads

import (
	"context"
	"time"

	"github.com/agentydragon/ducktape/agentplane/action_service/api/contracts/action_servicepb"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/admission/catalog"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/serviceexec"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/store"
	pb "github.com/agentydragon/ducktape/agentplane/thread_service/api/threads/threadspb"
	"github.com/google/uuid"
)

type readArgs struct {
	ThreadID uuid.UUID `json:"thread_id"`
	Before   *int64    `json:"before_position,omitempty" jsonschema:"minimum=1"`
	After    *int64    `json:"after_change,omitempty" jsonschema:"minimum=0"`
	Limit    int32     `json:"limit,omitempty" jsonschema:"minimum=1,maximum=100"`
}
type messageArgs struct {
	ThreadID  uuid.UUID `json:"thread_id"`
	MessageID uuid.UUID `json:"message_id"`
	Revision  int64     `json:"revision,omitempty" jsonschema:"minimum=1"`
}
type postArgs struct {
	ThreadID uuid.UUID `json:"thread_id"`
	Body     string    `json:"body" jsonschema:"minLength=1,maxLength=32768"`
}
type editArgs struct {
	ThreadID  uuid.UUID `json:"thread_id"`
	MessageID uuid.UUID `json:"message_id"`
	Expected  int64     `json:"expected_revision" jsonschema:"minimum=1"`
	Body      string    `json:"body" jsonschema:"minLength=1,maxLength=32768"`
}

type executor struct {
	read    catalog.Input[readArgs]
	message catalog.Input[messageArgs]
	post    catalog.Input[postArgs]
	edit    catalog.Input[editArgs]
}

func NewExecutor(delegated, service serviceexec.Peers, budget time.Duration) (*serviceexec.Executor, error) {
	var e executor
	var err error
	read := &catalog.ToolAnnotations{ReadOnlyHint: new(true), OpenWorldHint: new(false)}
	write := &catalog.ToolAnnotations{ReadOnlyHint: new(false), DestructiveHint: new(false), OpenWorldHint: new(false)}
	if e.read, err = catalog.NewServiceInput[readArgs](budget, "read_thread", "Read current authored messages newest first. Page backward with before_position. Alternatively use after_change (zero for the start) for revisions in ascending change order. Continue from the last returned change, not the thread head. Limit 1–100.", "Read Thread", read); err != nil {
		return nil, err
	}
	if e.message, err = catalog.NewServiceInput[messageArgs](budget, "read_message", "Read a single Thread message at a specific revision or omit revision for the latest.", "Read message", read); err != nil {
		return nil, err
	}
	if e.post, err = catalog.NewServiceInput[postArgs](budget, "post_message", "Publish a new message to the Thread as the calling Identity. All participants can read it. Body up to 32768 UTF-8 bytes.", "Post message", write); err != nil {
		return nil, err
	}
	if e.edit, err = catalog.NewServiceInput[editArgs](budget, "edit_message", "Replace your own Thread message if expected_revision is still current. Prior revisions remain readable. Reread on conflict.", "Edit message", write); err != nil {
		return nil, err
	}
	return serviceexec.New(delegated, service, RequiredServicePeers, map[string]catalog.ActionDefinition{
		e.read.Name(): e.read.Definition(), e.message.Name(): e.message.Definition(), e.post.Name(): e.post.Definition(), e.edit.Name(): e.edit.Definition(),
	}, e.dispatch), nil
}

func RequiredServicePeers(action string) serviceexec.ServicePeerRequirements {
	switch action {
	case "read_thread", "read_message", "post_message", "edit_message":
		return serviceexec.ServicePeerRequirements{Threads: true}
	}
	return serviceexec.ServicePeerRequirements{}
}

func (e executor) dispatch(ctx context.Context, r store.ExecutionRequest, peers serviceexec.SelectedPeers) (any, error) {
	const source = "Thread Service"
	switch r.Action.Name {
	case e.read.Name():
		a, err := e.read.Decode(ctx, r.Arguments)
		if err != nil {
			return nil, err
		}
		req := &pb.ReadThreadRequest{ThreadId: a.ThreadID.String(), Limit: a.Limit}
		switch {
		case a.Before != nil && a.After != nil:
			return nil, serviceexec.Refuse(action_servicepb.ExecutionErrorKind_EXECUTION_ERROR_KIND_INVALID_ARGUMENTS, "choose before_position or after_change")
		case a.Before != nil:
			req.Cursor = &pb.ReadThreadRequest_BeforePosition{BeforePosition: *a.Before}
		case a.After != nil:
			req.Cursor = &pb.ReadThreadRequest_AfterChange{AfterChange: *a.After}
		}
		out, err := peers.Threads.ReadThread(ctx, req)
		return serviceexec.RPCReadResult(source, out, err)
	case e.message.Name():
		a, err := e.message.Decode(ctx, r.Arguments)
		if err != nil {
			return nil, err
		}
		out, err := peers.Threads.ReadThreadMessage(ctx, &pb.ReadThreadMessageRequest{ThreadId: a.ThreadID.String(), MessageId: a.MessageID.String(), Revision: a.Revision})
		return serviceexec.RPCReadResult(source, out, err)
	case e.post.Name():
		a, err := e.post.Decode(ctx, r.Arguments)
		if err != nil {
			return nil, err
		}
		out, err := peers.Threads.PostThreadMessage(ctx, &pb.PostThreadMessageRequest{ThreadId: a.ThreadID.String(), IdempotencyKey: r.RequestID.String(), Body: a.Body})
		if err != nil {
			return nil, serviceexec.WriteFailure(source, err)
		}
		return serviceexec.ProtoResult(out)
	case e.edit.Name():
		a, err := e.edit.Decode(ctx, r.Arguments)
		if err != nil {
			return nil, err
		}
		out, err := peers.Threads.EditThreadMessage(ctx, &pb.EditThreadMessageRequest{ThreadId: a.ThreadID.String(), IdempotencyKey: r.RequestID.String(), MessageId: a.MessageID.String(), ExpectedRevision: a.Expected, Body: a.Body})
		if err != nil {
			return nil, serviceexec.WriteFailure(source, err)
		}
		return serviceexec.ProtoResult(out)
	default:
		return nil, serviceexec.Refuse(action_servicepb.ExecutionErrorKind_EXECUTION_ERROR_KIND_UNKNOWN_ACTION, "unknown Thread action %q", r.Action.Name)
	}
}
