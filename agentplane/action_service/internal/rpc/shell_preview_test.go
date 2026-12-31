package rpc

import (
	"slices"
	"strings"
	"testing"

	"github.com/agentydragon/ducktape/agentplane/action_service/api/operator_action_servicepb"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/store"
)

func TestShellCommandPreviewUsesRecordedContract(t *testing.T) {
	s := serve(t)
	getPreview := func(request store.ActionRequest) *operator_action_servicepb.ShellCommandPreview {
		t.Helper()
		got, err := s.operators.GetShellCommandPreview(as(t, s.operatorToken),
			&operator_action_servicepb.GetShellCommandPreviewRequest{RequestId: request.ID.String()})
		if err != nil {
			t.Fatal(err)
		}
		return got.GetPreview()
	}

	const podArgs = `{"name":"app-1","namespace":"stage","command":["sh","-c","echo one; echo two","runner","first\nsecond"]}`
	wrapped := s.submitPresentedAction(t, "kubernetes_admin", "pods_exec", podArgs, podsExecPresentation, "test-kubernetes")
	if preview := getPreview(wrapped); preview.GetProgram() != "sh -c" || preview.GetShellText() != "echo one\necho two\n" ||
		!slices.Equal(preview.GetPositionalArguments(), []string{"runner", "first\nsecond"}) {
		t.Errorf("pod exec preview = %v", preview)
	}

	const sshArgs = `{"host":"worker-1","command":"cd /srv && ls; df -h /srv"}`
	renamed := s.submitPresentedAction(t, "lab-ssh", "run_command", sshArgs, sshExecPresentation, "test-ssh")
	if got := getPreview(renamed); !got.GetChanged() || got.GetProgram() != "" ||
		!strings.Contains(got.GetShellText(), "cd /srv && ls\n") {
		t.Errorf("aliased SSH preview = %v", got)
	}
	for _, receipt := range []store.ActionRequest{
		s.submitAction(t, "ssh", "exec", sshArgs),
		s.submitAction(t, "test-group", "test-action", sshArgs),
		s.submitPresentedAction(t, "test-group", "test-action", podArgs, sshExecPresentation, "test-ssh"),
		s.submitPresentedAction(t, "test-group", "test-action", sshArgs, podsExecPresentation, "test-kubernetes"),
		s.submitPresentedAction(t, "test-group", "test-action", sshArgs, "test.unknown", "test-other"),
	} {
		if got := getPreview(receipt); got != nil {
			t.Errorf("request %s unexpectedly got a preview: %v", receipt.ID, got)
		}
	}
}
