package cli

import (
	"context"
	"strings"
	"testing"

	"github.com/agentydragon/ducktape/agentplane/grpc/discovery"

	historypb "github.com/agentydragon/ducktape/agentplane/history_service/api/history_servicepb"
	"github.com/agentydragon/ducktape/agentplane/testing/grpcserver"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/encoding/protojson"
)

const (
	ownedSessionID   = "00000000-0000-4000-8000-0000000000c1"
	foreignSessionID = "00000000-0000-4000-8000-0000000000c2"
)

type historyFixture struct {
	historypb.UnimplementedHistoryServiceServer
	unaryLog
}

func (f *historyFixture) GetSessionSummary(_ context.Context, request *historypb.GetSessionSummaryRequest) (*historypb.GetSessionSummaryResponse, error) {
	if request.GetSessionId() == foreignSessionID {
		return nil, status.Error(codes.NotFound, "not found")
	}
	return &historypb.GetSessionSummaryResponse{Summary: &historypb.SessionSummary{SessionId: request.GetSessionId()}}, nil
}

func (f *historyFixture) ReadSessionEvents(_ context.Context, _ *historypb.ReadSessionEventsRequest) (*historypb.ReadSessionEventsResponse, error) {
	return &historypb.ReadSessionEventsResponse{LastCursor: 17, Removed: []*historypb.CursorRange{{First: 7, Last: 9}}}, nil
}

func TestHistoryCommandsCallNativeRPCs(t *testing.T) {
	fixture := &historyFixture{}
	server := fixture.newServer()
	historypb.RegisterHistoryServiceServer(server, fixture)
	if err := discovery.Register(server, &historypb.HistoryService_ServiceDesc); err != nil {
		t.Fatal(err)
	}
	address := grpcserver.Serve(t, server)
	env := listService(map[string]string{}, "history", "http://"+address)
	code, stdout, stderr := invoke(env, "--json", "rpc", "history", "GetSessionSummary", `{"sessionId":"`+ownedSessionID+`"}`)
	summary := &historypb.GetSessionSummaryResponse{}
	if code != 0 || stderr != "" || protojson.Unmarshal([]byte(stdout), summary) != nil || summary.GetSummary().GetSessionId() != ownedSessionID {
		t.Fatalf("summary: exit %d, stdout %q, stderr %q", code, stdout, stderr)
	}
	code, stdout, stderr = invoke(env, "--json", "rpc", "history", "ReadSessionEvents", `{"sessionId":"`+ownedSessionID+`","afterCursor":"5","limit":10}`)
	response := &historypb.ReadSessionEventsResponse{}
	if code != 0 || stderr != "" || protojson.Unmarshal([]byte(stdout), response) != nil || response.GetLastCursor() != 17 || len(response.GetRemoved()) != 1 {
		t.Fatalf("events: exit %d, stdout %q, stderr %q", code, stdout, stderr)
	}
	request := onlyRequest[*historypb.ReadSessionEventsRequest](t, &fixture.unaryLog)
	if request.GetSessionId() != ownedSessionID || request.GetAfterCursor() != 5 || request.GetLimit() != 10 {
		t.Fatalf("request = %v", request)
	}
	if authorization := fixture.authorization(); len(authorization) != 0 {
		t.Fatalf("unexpected bearer %v", authorization)
	}
	code, stdout, stderr = invoke(env, "--json", "rpc", "history", "GetSessionSummary", `{"sessionId":"`+foreignSessionID+`"}`)
	if code != 5 || stdout != "" || !strings.Contains(stderr, "NOT_FOUND") {
		t.Fatalf("foreign summary: exit %d, stdout %q, stderr %q", code, stdout, stderr)
	}
}
