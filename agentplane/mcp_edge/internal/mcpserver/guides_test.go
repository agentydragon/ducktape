package mcpserver

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/agentydragon/ducktape/agentplane/docs/api/docspb"
	"github.com/agentydragon/ducktape/agentplane/testing/jsonassert"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

type guideClient func(context.Context, *docspb.GetGuideRequest, ...grpc.CallOption) (*docspb.GetGuideResponse, error)

func (c guideClient) GetGuide(ctx context.Context, request *docspb.GetGuideRequest, opts ...grpc.CallOption) (*docspb.GetGuideResponse, error) {
	return c(ctx, request, opts...)
}

func TestGuideToolReadsServiceWithoutActionBackend(t *testing.T) {
	docs := guideClient(func(_ context.Context, req *docspb.GetGuideRequest, _ ...grpc.CallOption) (*docspb.GetGuideResponse, error) {
		switch req.GetPath() {
		case "":
			return &docspb.GetGuideResponse{Path: "/index.md", Markdown: "# Test index"}, nil
		case "/test_page.md":
			return &docspb.GetGuideResponse{Path: req.GetPath(), Markdown: "# Test page"}, nil
		default:
			return nil, status.Error(codes.NotFound, "test guide not found")
		}
	})
	recorder := &recordingCore{}
	session := newHarness(t, recorder.core(nil, noWatch), Options{MaxWaitSeconds: 30, Docs: docs}).connect(t, callerToken)
	for _, tc := range []struct {
		input, path, markdown string
	}{
		{`{}`, "/index.md", "# Test index"},
		{`{"path":"/test_page.md"}`, "/test_page.md", "# Test page"},
	} {
		result := callTool(t, session, "get_guide", tc.input)
		want := &docspb.GetGuideResponse{Path: tc.path, Markdown: tc.markdown}
		if result.IsError {
			t.Fatal(text(t, result))
		}
		jsonassert.SameMarshaledValue(t, "guide text", json.RawMessage(text(t, result)), want)
		jsonassert.SameMarshaledValue(t, "structured guide", result.StructuredContent, want)
	}
	missing := callTool(t, session, "get_guide", `{"path":"/missing.md"}`)
	if !missing.IsError {
		t.Fatalf("missing guide returned %s", text(t, missing))
	}
	rpcs, callers := recorder.recorded()
	if operations, _ := withoutCatalogRPC(rpcs, callers); len(operations) != 0 {
		t.Errorf("guide called Action APIs: %v", operations)
	}
}
