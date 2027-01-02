package cli

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/grpc/discovery"

	dispatcherpb "github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/api/session_dispatcherpb"
	"github.com/agentydragon/ducktape/agentplane/testing/grpcserver"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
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

func sendArgs(extra ...string) []string {
	return append([]string{"notifications", "send", "test-recipient-session"}, extra...)
}

func TestSendAMessageFromThisSession(t *testing.T) {
	servicer := messaging(acceptedEntry(), nil)
	code, stdout, stderr := invoke(serveMailbox(t, servicer), sendArgs("--body", "Please review the change.")...)
	sent := received[*dispatcherpb.AppendMailboxMessageRequest](&servicer.unaryLog)
	if code != 0 || len(sent) != 1 || decodeObject(t, stdout)["message"].(map[string]any)["messageId"] != sentMessageID {
		t.Fatalf("exit %d, %d sends, stdout %q, stderr %q", code, len(sent), stdout, stderr)
	}
	want := &dispatcherpb.AppendMailboxMessageRequest{
		SessionId: "test-recipient-session",
		Message: &dispatcherpb.MailboxMessage{
			IdempotencyKey: sent[0].GetMessage().GetIdempotencyKey(), Body: "Please review the change.", FromSession: proto.String("test-session"),
		},
	}
	if !proto.Equal(sent[0], want) {
		t.Errorf("sent %v, want %v: addressed by Session ID, from AGENTPLANE_SESSION_ID, naming no sender", sent[0], want)
	}
	// The generated key is on stderr before the request, for a retry with --key.
	if got := decodeObject(t, stderr); sent[0].GetMessage().GetIdempotencyKey() == "" || got["idempotency_key"] != sent[0].GetMessage().GetIdempotencyKey() {
		t.Errorf("stderr %q, want the generated key %q", stderr, sent[0].GetMessage().GetIdempotencyKey())
	}
}

func TestSendTakesTheTextFromStdinAndItsOptionsFromFlags(t *testing.T) {
	servicer := messaging(acceptedEntry(), nil)
	env := serveMailbox(t, servicer)
	c := newCLI(env, "line one\nline two\n")
	code := c.run(sendArgs("--body-file", "-", "--from-session", "test-flag-session", "--key", "test-key")...)
	delete(env, "AGENTPLANE_SESSION_ID")
	invoke(env, sendArgs("--body", "test body", "--key", "test-key-2")...)
	sent := received[*dispatcherpb.AppendMailboxMessageRequest](&servicer.unaryLog)
	if code != 0 || len(sent) != 2 {
		t.Fatalf("exit %d, %d sends, stderr %q", code, len(sent), c.stderr.String())
	}
	if got := sent[0].GetMessage(); got.GetBody() != "line one\nline two\n" || sent[0].GetSessionId() != "test-recipient-session" ||
		got.GetFromSession() != "test-flag-session" || got.GetIdempotencyKey() != "test-key" {
		t.Errorf("sent %v; want stdin as given and the flags' Session label and key", sent[0])
	}
	if c.stderr.String() != "" {
		t.Errorf("stderr %q, want nothing when --key is given", c.stderr.String())
	}
	shown := decodeObject(t, c.stdout.String())
	if shown["createdAt"] != "2026-01-08T00:00:00Z" || shown["message"].(map[string]any)["messageId"] != sentMessageID {
		t.Errorf("stdout %q does not contain the returned entry", c.stdout.String())
	}
	if sent[1].GetMessage().FromSession != nil {
		t.Errorf("from_session %q without AGENTPLANE_SESSION_ID, want none", sent[1].GetMessage().GetFromSession())
	}
}

func TestSendRefusesAMalformedCommandBeforeSending(t *testing.T) {
	servicer := messaging(acceptedEntry(), nil)
	env := serveMailbox(t, servicer)
	for name, args := range map[string][]string{
		"extra destination": {"notifications", "send", "test-ns/test-recipient", "test-recipient-session", "--body", "x"},
		"no text":           sendArgs(),
		"two texts":         sendArgs("--body", "x", "--body-file", "-"),
		"missing file":      sendArgs("--body-file", t.TempDir()+"/test-missing"),
	} {
		if code, stdout, _ := invoke(env, args...); code != 2 || stdout != "" {
			t.Errorf("%s: exit %d, stdout %q; want exit 2", name, code, stdout)
		}
	}
	if sent := received[*dispatcherpb.AppendMailboxMessageRequest](&servicer.unaryLog); len(sent) != 0 {
		t.Errorf("%d sends, want none", len(sent))
	}
}

func TestSendExitsWithWhatTheRefusalAsks(t *testing.T) {
	for _, tc := range []struct {
		code codes.Code
		name string
		exit int
	}{
		{codes.PermissionDenied, "PERMISSION_DENIED", 1},
		{codes.FailedPrecondition, "FAILED_PRECONDITION", 1},
		{codes.Unavailable, "UNAVAILABLE", 3},
		{codes.ResourceExhausted, "RESOURCE_EXHAUSTED", 3},
		{codes.AlreadyExists, "ALREADY_EXISTS", 4},
		{codes.NotFound, "NOT_FOUND", 5},
	} {
		t.Run(tc.name, func(t *testing.T) {
			servicer := messaging(nil, status.Error(tc.code, "test refusal"))
			exit, stdout, stderr := invoke(serveMailbox(t, servicer), sendArgs("--body", "x", "--key", "test-key")...)
			if got := errorOf(t, stderr); exit != tc.exit || stdout != "" || got.Code != tc.name {
				t.Errorf("exit %d, stdout %q, envelope %+v; want exit %d", exit, stdout, got, tc.exit)
			}
		})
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
