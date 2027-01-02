package cli

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/grpc/discovery"

	dispatcherpb "github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/api/session_dispatcherpb"
	"github.com/agentydragon/ducktape/agentplane/testing/grpcserver"
	"google.golang.org/protobuf/types/known/timestamppb"
)

const sentMessageID = "00000000-0000-0000-0000-0000000000c1"

var mailboxTime = time.Date(2026, 1, 8, 0, 0, 0, 0, time.UTC)

// mailboxServer is the Session Dispatcher's mailbox API with canned answers. The CLI reaches it directly over
// gRPC, so its typed requests and status codes are what the Dispatcher would see.
type mailboxServer struct {
	dispatcherpb.UnimplementedSessionDispatcherServiceServer

	status func(*dispatcherpb.GetMailboxStatusRequest) (*dispatcherpb.MailboxStatus, error)
	read   func(*dispatcherpb.ReadMailboxRequest) (*dispatcherpb.ReadMailboxResponse, error)
	ack    func(*dispatcherpb.AcknowledgeMailboxRequest) (*dispatcherpb.Mailbox, error)
	send   func(*dispatcherpb.AppendMailboxMessageRequest) (*dispatcherpb.MailboxEntry, error)
	lookup func(*dispatcherpb.GetMailboxMessageRequest) (*dispatcherpb.MailboxSentMessage, error)

	unaryLog
}

func (s *mailboxServer) GetMailboxStatus(_ context.Context, request *dispatcherpb.GetMailboxStatusRequest) (*dispatcherpb.GetMailboxStatusResponse, error) {
	current, err := s.status(request)
	return &dispatcherpb.GetMailboxStatusResponse{Status: current}, err
}

func (s *mailboxServer) ReadMailbox(_ context.Context, request *dispatcherpb.ReadMailboxRequest) (*dispatcherpb.ReadMailboxResponse, error) {
	return s.read(request)
}

func (s *mailboxServer) AcknowledgeMailbox(_ context.Context, request *dispatcherpb.AcknowledgeMailboxRequest) (*dispatcherpb.AcknowledgeMailboxResponse, error) {
	mailbox, err := s.ack(request)
	return &dispatcherpb.AcknowledgeMailboxResponse{Mailbox: mailbox}, err
}

func (s *mailboxServer) AppendMailboxMessage(_ context.Context, request *dispatcherpb.AppendMailboxMessageRequest) (*dispatcherpb.AppendMailboxMessageResponse, error) {
	entry, err := s.send(request)
	return &dispatcherpb.AppendMailboxMessageResponse{Entry: entry}, err
}

func (s *mailboxServer) GetMailboxMessage(_ context.Context, request *dispatcherpb.GetMailboxMessageRequest) (*dispatcherpb.GetMailboxMessageResponse, error) {
	message, err := s.lookup(request)
	return &dispatcherpb.GetMailboxMessageResponse{Message: message}, err
}

// serveMailbox runs the Dispatcher servicer and returns the environment that reaches it, as a Session in a
// Environment has it.
func serveMailbox(t *testing.T, servicer *mailboxServer) map[string]string {
	t.Helper()
	server := servicer.newServer()
	dispatcherpb.RegisterSessionDispatcherServiceServer(server, servicer)
	if err := discovery.Register(server, &dispatcherpb.SessionDispatcherService_ServiceDesc); err != nil {
		t.Fatal(err)
	}
	return listService(map[string]string{"AGENTPLANE_SESSION_ID": "test-session"}, "sessions", "http://"+grpcserver.Serve(t, server))
}

func testMailbox() *dispatcherpb.Mailbox {
	return &dispatcherpb.Mailbox{SessionId: "test-session", MailboxId: "test-mailbox", LastCursor: 3, Acknowledged: 1, Covered: 2}
}

func acceptedEntry() *dispatcherpb.MailboxEntry {
	return &dispatcherpb.MailboxEntry{
		Cursor: 4, CreatedAt: timestamppb.New(mailboxTime),
		Content: &dispatcherpb.MailboxEntry_Message{Message: &dispatcherpb.MailboxMessage{MessageId: sentMessageID, IdempotencyKey: "test-key", Body: "x"}},
	}
}

// messaging is a servicer whose send answers with entry, or fails with err.
func messaging(entry *dispatcherpb.MailboxEntry, err error) *mailboxServer {
	return &mailboxServer{
		send: func(*dispatcherpb.AppendMailboxMessageRequest) (*dispatcherpb.MailboxEntry, error) { return entry, err },
	}
}

func TestReflectedInbox(t *testing.T) {
	inbox := testMailbox()
	env := serveMailbox(t, &mailboxServer{
		read: func(req *dispatcherpb.ReadMailboxRequest) (*dispatcherpb.ReadMailboxResponse, error) {
			if req.GetSessionId() != inbox.SessionId || req.GetAfterCursor() != 2 {
				t.Errorf("read %v", req)
			}
			return &dispatcherpb.ReadMailboxResponse{Mailbox: inbox, Entries: []*dispatcherpb.MailboxEntry{acceptedEntry()}}, nil
		},
		ack: func(req *dispatcherpb.AcknowledgeMailboxRequest) (*dispatcherpb.Mailbox, error) {
			if req.GetSessionId() != inbox.SessionId || req.GetThroughCursor() != 3 {
				t.Errorf("ack %v", req)
			}
			return inbox, nil
		},
	})
	for _, tc := range []struct{ method, input, contains string }{
		{"ReadMailbox", `{"sessionId":"test-session","afterCursor":"2"}`, sentMessageID},
		{"AcknowledgeMailbox", `{"sessionId":"test-session","throughCursor":"3"}`, "test-mailbox"},
	} {
		code, out, stderr := invoke(env, "rpc", "sessions", tc.method, tc.input)
		if code != 0 || !strings.Contains(out, tc.contains) {
			t.Errorf("%s: %d %s %s", tc.method, code, out, stderr)
		}
	}
}
