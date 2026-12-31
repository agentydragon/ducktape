package rpc

import (
	"context"

	"github.com/agentydragon/ducktape/agentplane/action_service/api/operator_action_servicepb"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/shellpreview"
)

const (
	sshExecPresentation  = "shell.ssh_exec"
	podsExecPresentation = "shell.pods_exec"
)

// GetShellCommandPreview formats the command of a supported recorded Action without consulting
// its executor. The saved arguments remain authoritative.
func (s *OperatorService) GetShellCommandPreview(ctx context.Context, request *operator_action_servicepb.GetShellCommandPreviewRequest) (*operator_action_servicepb.GetShellCommandPreviewResponse, error) {
	receipt, err := s.previewRequest(ctx, request.GetRequestId())
	if err != nil {
		return nil, err
	}
	var shape shellpreview.CommandShape
	switch receipt.PresentationContract {
	case sshExecPresentation:
		shape = shellpreview.ShellText
	case podsExecPresentation:
		shape = shellpreview.ShellArgv
	default:
		return &operator_action_servicepb.GetShellCommandPreviewResponse{}, nil
	}
	command, ok := shellpreview.FromArguments(receipt.Arguments, shape)
	if !ok {
		return &operator_action_servicepb.GetShellCommandPreviewResponse{}, nil
	}
	program := command.Program
	preview := &operator_action_servicepb.ShellCommandPreview{
		ShellText:           command.Text,
		Changed:             command.Changed,
		PositionalArguments: command.PositionalArguments,
	}
	if program != "" {
		preview.Program = &program
	}
	return &operator_action_servicepb.GetShellCommandPreviewResponse{Preview: preview}, nil
}
