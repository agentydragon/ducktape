package typedbackend

import (
	"context"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	pb "github.com/agentydragon/ducktape/agentplane/env/api/executorpb"
	"github.com/agentydragon/ducktape/agentplane/env/runtime/execution/native"
	"github.com/agentydragon/ducktape/agentplane/env/runtime/execution/testing/limitstest"
)

func TestCloseFileMarksUnknownHandle(t *testing.T) {
	core, err := native.NewWithLimits(limitstest.Native())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = core.Close() })
	scope := &pb.ExecutionScope{Attribution: &pb.ExecutionScope_IdentityUid{IdentityUid: "test-identity"}}
	session, err := core.OpenAttributedSession(attribution(scope), "")
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "sample")
	if err := os.WriteFile(path, []byte("hello"), 0600); err != nil {
		t.Fatal(err)
	}
	server := New(core, nil)
	ctx := context.Background()
	opened, err := server.OpenFile(ctx, &pb.OpenFileRequest{Scope: scope, ExecutionSessionId: session.ID(), RequestId: "open", HandleId: "test-handle", Path: (&url.URL{Scheme: "file", Path: path}).String()})
	if err != nil || opened.GetStatus().GetOutcome() != pb.ExecutionStatus_OUTCOME_COMPLETED {
		t.Fatalf("open file = %v, %v", opened, err)
	}
	closeHandle := func() *pb.ExecutionStatus {
		t.Helper()
		response, err := server.CloseFile(ctx, &pb.CloseFileRequest{Scope: scope, ExecutionSessionId: session.ID(), RequestId: "close", HandleId: "test-handle"})
		if err != nil {
			t.Fatal(err)
		}
		return response.GetStatus()
	}
	if status := closeHandle(); status.GetOutcome() != pb.ExecutionStatus_OUTCOME_COMPLETED || status.UpstreamCode != nil {
		t.Fatalf("first close = %v", status)
	}
	if status := closeHandle(); status.GetOutcome() != pb.ExecutionStatus_OUTCOME_REJECTED || status.GetUpstreamCode() != UnknownFileCode {
		t.Fatalf("second close = %v, want rejection with UnknownFileCode", status)
	}
}

func TestStartRejectsDefaultExcludes(t *testing.T) {
	core, err := native.NewWithLimits(limitstest.Native())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = core.Close() })
	scope := &pb.ExecutionScope{Attribution: &pb.ExecutionScope_IdentityUid{IdentityUid: "test-identity"}}
	session, err := core.OpenAttributedSession(attribution(scope), "")
	if err != nil {
		t.Fatal(err)
	}
	response, err := New(core, nil).StartProcess(t.Context(), &pb.StartProcessRequest{
		Scope: scope, ExecutionSessionId: session.ID(), ProcessId: "p", Argv: []string{"/bin/true"}, Cwd: "file:///tmp",
		EnvironmentPolicy: &pb.ExecutionEnvironmentPolicy{Inherit: "none", IgnoreDefaultExcludes: false},
	})
	if err != nil || response.GetStatus().GetOutcome() != pb.ExecutionStatus_OUTCOME_REJECTED || !strings.Contains(response.GetStatus().GetMessage(), "ignore_default_excludes") {
		t.Fatalf("start = %v, %v", response, err)
	}
}
