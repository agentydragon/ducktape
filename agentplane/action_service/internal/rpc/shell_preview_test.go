package rpc

import (
	"testing"

	"github.com/agentydragon/ducktape/agentplane/action_service/api/contracts/operator_action_servicepb"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/store"
	"google.golang.org/grpc/codes"
)

func TestShellCommandPreviewRedrawsOnlyExecReceipts(t *testing.T) {
	namespace := newPolicyNamespace(t)
	s := serveWithPolicyOptions(t, newCatalog(t, submissionCatalog), namespace, namespace.watch(t), nil, IntegrationPreviews{})
	wantsPreview := func(request store.ActionRequest) *operator_action_servicepb.ShellCommandPreview {
		t.Helper()
		got, err := s.operators.GetShellCommandPreview(as(t, s.operatorToken),
			&operator_action_servicepb.GetShellCommandPreviewRequest{RequestId: request.ID.String()})
		if err != nil {
			t.Fatal(err)
		}
		if got.GetPreview() == nil {
			t.Fatalf("request %s got no preview", request.ID)
		}
		return got.GetPreview()
	}

	wrapped := s.submitAction(t, "kubernetes_admin", "pods_exec",
		`{"name":"postgres-1","namespace":"agentplane-staging","command":["sh","-c","echo one; echo two"]}`)
	preview := wantsPreview(wrapped)
	if preview.GetProgram() != "sh -c" {
		t.Errorf("pod exec program = %q; want the interpreter receiving the script", preview.GetProgram())
	}
	if want := "echo one\necho two\n"; preview.GetShellText() != want {
		t.Errorf("pod exec shell = %q; want one statement per line (want %q)", preview.GetShellText(), want)
	}

	recorded := s.submitAction(t, "ssh", "exec",
		`{"host":"worker-1","user":"root","command":"set +e; uptime; journalctl -k --no-pager | tail -3"}`)
	line := wantsPreview(recorded)
	if line.GetProgram() != "" {
		t.Errorf("ssh exec program = %q; want none, since the saved command is already shell", line.GetProgram())
	}
	if !line.GetChanged() || line.GetShellText() == "set +e; uptime; journalctl -k --no-pager | tail -3" {
		t.Errorf("ssh exec shell = %q; want the saved one-liner laid out over lines", line.GetShellText())
	}

	truncated := s.submitAction(t, "ssh", "exec", `{"host":"worker-1","user":"root","command":"if [ -e x ]; then"}`)
	got, err := s.operators.GetShellCommandPreview(as(t, s.operatorToken),
		&operator_action_servicepb.GetShellCommandPreviewRequest{RequestId: truncated.ID.String()})
	if err != nil {
		t.Fatal(err)
	}
	if got.GetPreview() != nil {
		t.Errorf("a truncated fragment got a preview: %v", got.GetPreview())
	}

	for _, unrelated := range []store.ActionRequest{
		s.submitAction(t, "gmail", "drafts_delete", `{"draft_id":"d1"}`),
		s.submitAction(t, "test-group", "test-action", `{"target":"api"}`),
	} {
		_, err := s.operators.GetShellCommandPreview(as(t, s.operatorToken),
			&operator_action_servicepb.GetShellCommandPreviewRequest{RequestId: unrelated.ID.String()})
		wantCode(t, "request without an exec command", err, codes.InvalidArgument)
	}
}
