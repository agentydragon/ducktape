package cli

import (
	"context"
	"testing"

	"github.com/agentydragon/ducktape/agentplane/cli/internal/invocation"
	"github.com/agentydragon/ducktape/agentplane/docs/api/docspb"
	"github.com/agentydragon/ducktape/agentplane/testing/grpcserver"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

type guideService struct {
	docspb.UnimplementedDocsServiceServer
}

func (guideService) GetGuide(_ context.Context, request *docspb.GetGuideRequest) (*docspb.GetGuideResponse, error) {
	switch request.GetPath() {
	case "":
		return &docspb.GetGuideResponse{Path: "/index.md", Markdown: "# Test index\n"}, nil
	case "/test_page.md":
		return &docspb.GetGuideResponse{Path: request.GetPath(), Markdown: "# Test page\n"}, nil
	default:
		return nil, status.Error(codes.NotFound, "test guide not found")
	}
}

func TestGuidePrintsRPCResponse(t *testing.T) {
	var requests unaryLog
	server := requests.newServer()
	docspb.RegisterDocsServiceServer(server, guideService{})
	env := listService(map[string]string{}, "test_docs", "http://"+grpcserver.Serve(t, server))
	for _, tc := range []struct {
		args               []string
		wantPath, markdown string
	}{
		{nil, "/index.md", "# Test index\n"},
		{[]string{"/test_page.md"}, "/test_page.md", "# Test page\n"},
	} {
		code, stdout, stderr := invoke(env, append([]string{"guide"}, tc.args...)...)
		if code != 0 || stderr != "" {
			t.Fatalf("guide exit=%d stdout=%q stderr=%q", code, stdout, stderr)
		}
		got := decodeObject(t, stdout)
		if got["path"] != tc.wantPath || got["markdown"] != tc.markdown || len(got) != 2 {
			t.Errorf("guide response = %v", got)
		}
	}
	got := received[*docspb.GetGuideRequest](&requests)
	if len(got) != 2 || got[0].GetPath() != "" || got[1].GetPath() != "/test_page.md" {
		t.Errorf("guide requests = %v", got)
	}

	code, stdout, stderr := invoke(env, "guide", "/missing.md")
	if code != invocation.ExitNotFound || stdout != "" || errorOf(t, stderr).Code != "NOT_FOUND" {
		t.Errorf("missing guide exit=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
}
