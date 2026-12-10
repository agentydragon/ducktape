package rpc

import (
	"testing"

	"github.com/agentydragon/ducktape/agentplane/action_service/api/contracts/operator_action_servicepb"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/store"
)

func TestShellCommandPreviewLaysOutRecordedCommands(t *testing.T) {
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
	wantsNone := func(request store.ActionRequest) {
		t.Helper()
		got, err := s.operators.GetShellCommandPreview(as(t, s.operatorToken),
			&operator_action_servicepb.GetShellCommandPreviewRequest{RequestId: request.ID.String()})
		if err != nil {
			t.Fatal(err)
		}
		if got.GetPreview() != nil {
			t.Errorf("request %s got a preview: %v", request.ID, got.GetPreview())
		}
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

	// The saved arguments decide, not the Action's group and name, so a cluster that mounts the same
	// backend under another group key and a backend that renames its tool keep the preview.
	renamed := s.submitAction(t, "lab-ssh", "run_command",
		`{"host":"lab-1","command":"cd /srv/backups; du -sh ./* | sort -h | tail -3"}`)
	moved := wantsPreview(renamed)
	if !moved.GetChanged() || moved.GetShellText() == "cd /srv/backups; du -sh ./* | sort -h | tail -3" {
		t.Errorf("renamed group shell = %q; want the one-liner laid out over lines", moved.GetShellText())
	}

	truncated := s.submitAction(t, "ssh", "exec",
		`{"host":"worker-1","user":"root","command":"if [ -e x ]; then"}`)
	wantsNone(truncated)

	for _, noCommand := range []store.ActionRequest{
		s.submitAction(t, "gmail", "drafts_delete", `{"draft_id":"d1"}`),
		s.submitAction(t, "test-group", "test-action", `{"target":"api"}`),
		s.submitAction(t, "test-group", "test-action", `{"command":{"nested":"not a command"}}`),
	} {
		wantsNone(noCommand)
	}
}
