package rpc

import (
	"context"

	"github.com/agentydragon/ducktape/agentplane/action_service/api/contracts/operator_action_servicepb"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/shellpreview"
)

// shellPreviewActions are the exec-shaped Actions whose command argument is a command line: the pod
// exec of the Kubernetes MCP server, which records an argv array, and the SSH exec, which records
// the one string a login shell receives.
var shellPreviewActions = map[string]map[string]bool{
	"kubernetes":       {"pods_exec": true},
	"kubernetes_admin": {"pods_exec": true},
	"ssh":              {"exec": true},
}

// GetShellCommandPreview redraws the command a recorded exec Action runs, one statement per line,
// for whoever is reading the request. Nothing external is consulted: the preview is layout over the
// saved arguments, so the recorded command stays authoritative and a payload that does not parse as
// shell has no preview rather than a partial one.
func (s *OperatorService) GetShellCommandPreview(ctx context.Context, request *operator_action_servicepb.GetShellCommandPreviewRequest) (*operator_action_servicepb.GetShellCommandPreviewResponse, error) {
	receipt, err := s.previewRequest(ctx, request.GetRequestId())
	if err != nil {
		return nil, err
	}
	if !shellPreviewActions[receipt.Action.Group][receipt.Action.Name] {
		return nil, invalidRequest("request has no matching integration preview")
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
