package rpc

import (
	"context"

	"github.com/agentydragon/ducktape/agentplane/action_service/api/contracts/operator_action_servicepb"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/shellpreview"
)

// GetShellCommandPreview redraws the command a recorded Action saves, one statement per line, for
// whoever is reading the request. Action identity is not the test: a group key is a name the
// cluster's config chooses and an Action name is whatever the backend's tool list advertises, so
// either can change while the recorded command stays the same shape. What decides is the saved
// arguments. A `command` holding shell text or an argv array is a command line whoever recorded
// it, and a request whose arguments hold neither has no preview. Nothing external is consulted, so
// the recorded command stays authoritative and a payload that does not parse as shell has no
// preview rather than a partial one.
func (s *OperatorService) GetShellCommandPreview(ctx context.Context, request *operator_action_servicepb.GetShellCommandPreviewRequest) (*operator_action_servicepb.GetShellCommandPreviewResponse, error) {
	receipt, err := s.previewRequest(ctx, request.GetRequestId())
	if err != nil {
		return nil, err
	}
	command, ok := shellpreview.FromArguments(receipt.Arguments)
	if !ok {
		return &operator_action_servicepb.GetShellCommandPreviewResponse{}, nil
	}
	program := command.Program
	preview := &operator_action_servicepb.ShellCommandPreview{ShellText: command.Text, Changed: command.Changed}
	if program != "" {
		preview.Program = &program
	}
	return &operator_action_servicepb.GetShellCommandPreviewResponse{Preview: preview}, nil
}
