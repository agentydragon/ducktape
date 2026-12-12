package cli

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"
	dispatcherpb "github.com/agentydragon/ducktape/agentplane/session_dispatcher/dispatcher/api/session/session_dispatcherpb"
	"github.com/agentydragon/ducktape/agentplane/testing/grpcserver"
	"google.golang.org/grpc"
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
	dispatcherpb.UnimplementedSessionDispatcherServer

	status func(*dispatcherpb.GetMailboxStatusRequest) (*dispatcherpb.MailboxStatus, error)
	read   func(*dispatcherpb.ReadMailboxRequest) (*dispatcherpb.ReadMailboxResponse, error)
	ack    func(*dispatcherpb.AcknowledgeMailboxRequest) (*dispatcherpb.Mailbox, error)
	send   func(*dispatcherpb.AppendMailboxMessageRequest) (*dispatcherpb.MailboxEntry, error)
	lookup func(*dispatcherpb.GetMailboxMessageRequest) (*dispatcherpb.MailboxSentMessage, error)

	mu    sync.Mutex
	calls []proto.Message
}

func (s *mailboxServer) record(request proto.Message) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls = append(s.calls, request)
}

func receivedMailbox[T proto.Message](s *mailboxServer) []T {
	s.mu.Lock()
	defer s.mu.Unlock()
	var matching []T
	for _, call := range s.calls {
		if request, ok := call.(T); ok {
			matching = append(matching, request)
		}
	}
	return matching
}

func (s *mailboxServer) GetMailboxStatus(_ context.Context, request *dispatcherpb.GetMailboxStatusRequest) (*dispatcherpb.GetMailboxStatusResponse, error) {
	s.record(request)
	current, err := s.status(request)
	return &dispatcherpb.GetMailboxStatusResponse{Status: current}, err
}

func (s *mailboxServer) ReadMailbox(_ context.Context, request *dispatcherpb.ReadMailboxRequest) (*dispatcherpb.ReadMailboxResponse, error) {
	s.record(request)
	return s.read(request)
}

func (s *mailboxServer) AcknowledgeMailbox(_ context.Context, request *dispatcherpb.AcknowledgeMailboxRequest) (*dispatcherpb.AcknowledgeMailboxResponse, error) {
	s.record(request)
	mailbox, err := s.ack(request)
	return &dispatcherpb.AcknowledgeMailboxResponse{Mailbox: mailbox}, err
}

func (s *mailboxServer) AppendMailboxMessage(_ context.Context, request *dispatcherpb.AppendMailboxMessageRequest) (*dispatcherpb.AppendMailboxMessageResponse, error) {
	s.record(request)
	entry, err := s.send(request)
	return &dispatcherpb.AppendMailboxMessageResponse{Entry: entry}, err
}

func (s *mailboxServer) GetMailboxMessage(_ context.Context, request *dispatcherpb.GetMailboxMessageRequest) (*dispatcherpb.GetMailboxMessageResponse, error) {
	s.record(request)
	message, err := s.lookup(request)
	return &dispatcherpb.GetMailboxMessageResponse{Message: message}, err
}

// serveMailbox runs the Dispatcher servicer and returns the environment that reaches it, as a Session in a
// Sandbox has it.
func serveMailbox(t *testing.T, servicer *mailboxServer) map[string]string {
	t.Helper()
	server := grpc.NewServer()
	dispatcherpb.RegisterSessionDispatcherServer(server, servicer)
	return map[string]string{"AGENTPLANE_SESSIONS_URL": "http://" + grpcserver.Serve(t, server), "AGENTPLANE_SESSION_ID": "test-session"}
}

func testMailbox() *dispatcherpb.Mailbox {
	return &dispatcherpb.Mailbox{SessionId: "test-session", MailboxId: "test-mailbox", LastCursor: 3, Acknowledged: 1, Covered: 2}
}

func TestInboxGetReportsCursorsNoticeAndWhyItWaits(t *testing.T) {
	due := timestamppb.New(mailboxTime)
	servicer := &mailboxServer{status: func(*dispatcherpb.GetMailboxStatusRequest) (*dispatcherpb.MailboxStatus, error) {
		return &dispatcherpb.MailboxStatus{
			Mailbox: testMailbox(), UnannouncedCount: 1, UnacknowledgedCount: 2, NoticeDueAt: due,
			Wait: dispatcherpb.MailboxNoticeWait_MAILBOX_NOTICE_WAIT_DEBOUNCE,
			LatestNotice: &dispatcherpb.MailboxNotice{
				ThroughCursor: 2, State: dispatcherpb.DeliveryState_DELIVERY_STATE_RUNNER_ADMITTED, Reason: proto.String("test reason"),
			},
		}, nil
	}}
	code, stdout, stderr := invoke(serveMailbox(t, servicer), "notifications", "inbox", "get", "test-session")
	if requests := receivedMailbox[*dispatcherpb.GetMailboxStatusRequest](servicer); code != 0 || len(requests) != 1 || requests[0].GetSessionId() != "test-session" {
		t.Fatalf("exit %d, requests %v, stderr %q", code, requests, stderr)
	}
	for _, want := range []string{
		"inbox  test-mailbox", "last  3", "unannounced  1", "unacknowledged  2", "notice wait  debounce",
		"notice due 2026-01-08T00:00:00Z", "notice through  2  runner_admitted", `reason "test reason"`,
	} {
		if !strings.Contains(stdout, want) {
			t.Errorf("stdout %q does not contain %q", stdout, want)
		}
	}
}

func TestInboxReadPrintsEntriesWithTheirStoredContent(t *testing.T) {
	servicer := &mailboxServer{read: func(*dispatcherpb.ReadMailboxRequest) (*dispatcherpb.ReadMailboxResponse, error) {
		return &dispatcherpb.ReadMailboxResponse{
			Mailbox: testMailbox(),
			Entries: []*dispatcherpb.MailboxEntry{
				{Cursor: 2, CreatedAt: timestamppb.New(mailboxTime), Content: &dispatcherpb.MailboxEntry_Event{Event: &dispatcherpb.MailboxEvent{
					Provider: "github", SourceEventKey: "test-delivery", SubscriptionIds: []string{"test-sub-a", "test-sub-b"}, Payload: []byte(`{"a":"b"}`),
				}}},
				{Cursor: 3, CreatedAt: timestamppb.New(mailboxTime), Content: &dispatcherpb.MailboxEntry_Message{Message: &dispatcherpb.MailboxMessage{
					MessageId: sentMessageID, Sender: &identitypb.Identity{Name: "test-sender"}, SenderSandbox: "test-sandbox", SenderSandboxUid: "original-uid",
					Body: "line one\nline two", FromSession: proto.String("test-label"),
				}}},
			},
		}, nil
	}}
	env := serveMailbox(t, servicer)
	code, stdout, stderr := invoke(env, "notifications", "inbox", "read", "test-session", "--after", "1", "--limit", "5")
	reads := receivedMailbox[*dispatcherpb.ReadMailboxRequest](servicer)
	if code != 0 || len(reads) != 1 || reads[0].GetSessionId() != "test-session" || reads[0].GetAfterCursor() != 1 || reads[0].GetLimit() != 5 {
		t.Fatalf("exit %d, reads %v, stderr %q", code, reads, stderr)
	}
	for _, want := range []string{
		`entry 2  2026-01-08T00:00:00Z  event github "test-delivery"  subscriptions test-sub-a,test-sub-b  payload "{\"a\":\"b\"}"`,
		`entry 3  2026-01-08T00:00:00Z  message ` + sentMessageID + `  from test-sender in sandbox test-sandbox (original-uid)  session "test-label"  body "line one\nline two"`,
	} {
		if !strings.Contains(stdout, want) {
			t.Errorf("stdout %q does not contain %q", stdout, want)
		}
	}
	for _, args := range [][]string{
		{"notifications", "inbox", "read", "test-session", "--limit", "0"},
		{"notifications", "inbox", "read", "test-session", "--limit", "101"},
		{"notifications", "inbox", "read", "test-session", "--after", "-1"},
	} {
		if code, stdout, _ := invoke(env, args...); code != 2 || stdout != "" {
			t.Errorf("%v: exit %d, stdout %q; want a usage error", args, code, stdout)
		}
	}
	if reads := receivedMailbox[*dispatcherpb.ReadMailboxRequest](servicer); len(reads) != 1 {
		t.Errorf("%d reads after the malformed commands, want 1", len(reads))
	}
}

func TestInboxAckAddressesTheSessionAndRequiresACursor(t *testing.T) {
	servicer := &mailboxServer{ack: func(request *dispatcherpb.AcknowledgeMailboxRequest) (*dispatcherpb.Mailbox, error) {
		mailbox := testMailbox()
		mailbox.Acknowledged = request.GetThroughCursor()
		return mailbox, nil
	}}
	env := serveMailbox(t, servicer)
	if code, stdout, _ := invoke(env, "notifications", "inbox", "ack", "test-session"); code != 2 || stdout != "" {
		t.Errorf("ack without --through: exit %d, stdout %q; want a usage error", code, stdout)
	}
	code, stdout, stderr := invoke(env, "notifications", "inbox", "ack", "test-session", "--through", "3")
	acks := receivedMailbox[*dispatcherpb.AcknowledgeMailboxRequest](servicer)
	if code != 0 || len(acks) != 1 || acks[0].GetSessionId() != "test-session" || acks[0].GetThroughCursor() != 3 || !strings.Contains(stdout, "acknowledged  3") {
		t.Fatalf("exit %d, acks %v, stdout %q, stderr %q", code, acks, stdout, stderr)
	}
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
	code, stdout, stderr := invoke(serveMailbox(t, servicer), sendArgs("--body", "Please review the change.", "--json")...)
	sent := receivedMailbox[*dispatcherpb.AppendMailboxMessageRequest](servicer)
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
	sent := receivedMailbox[*dispatcherpb.AppendMailboxMessageRequest](servicer)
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
	if want := sentMessageID + "  to session test-recipient-session  accepted 2026-01-08T00:00:00Z"; !strings.Contains(c.stdout.String(), want) {
		t.Errorf("stdout %q does not contain %q", c.stdout.String(), want)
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
	if sent := receivedMailbox[*dispatcherpb.AppendMailboxMessageRequest](servicer); len(sent) != 0 {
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
			exit, stdout, stderr := invoke(serveMailbox(t, servicer), sendArgs("--body", "x", "--key", "test-key", "--json")...)
			if got := errorOf(t, stderr); exit != tc.exit || stdout != "" || got.Code != tc.name {
				t.Errorf("exit %d, stdout %q, envelope %+v; want exit %d", exit, stdout, got, tc.exit)
			}
		})
	}
}

func lookingUp(message *dispatcherpb.MailboxSentMessage, err error) *mailboxServer {
	return &mailboxServer{lookup: func(*dispatcherpb.GetMailboxMessageRequest) (*dispatcherpb.MailboxSentMessage, error) {
		return message, err
	}}
}

func TestMessageShowsWhatTheSenderCanFollow(t *testing.T) {
	servicer := lookingUp(&dispatcherpb.MailboxSentMessage{
		MessageId: sentMessageID, SessionId: "test-recipient-session", AcceptedAt: timestamppb.New(mailboxTime), Acknowledged: true,
	}, nil)
	code, stdout, stderr := invoke(serveMailbox(t, servicer), "notifications", "message", sentMessageID)
	looked := receivedMailbox[*dispatcherpb.GetMailboxMessageRequest](servicer)
	if code != 0 || len(looked) != 1 || looked[0].GetMessageId() != sentMessageID {
		t.Fatalf("exit %d, lookups %v, stderr %q", code, looked, stderr)
	}
	for _, want := range []string{sentMessageID, "to session test-recipient-session", "accepted 2026-01-08T00:00:00Z", "acknowledged"} {
		if !strings.Contains(stdout, want) {
			t.Errorf("stdout %q does not contain %q", stdout, want)
		}
	}
	if strings.Contains(stdout, "covered") {
		t.Errorf("stdout %q says covered, which this message is not", stdout)
	}
}

func TestMissingMessageKeepsJSONNullAndRejectsText(t *testing.T) {
	env := serveMailbox(t, lookingUp(nil, nil))
	if code, stdout, stderr := invoke(env, "notifications", "message", sentMessageID, "--json"); code != 0 || stdout != "null\n" {
		t.Errorf("--json: exit %d, stdout %q, stderr %q; want null", code, stdout, stderr)
	}
	if code, stdout, stderr := invoke(env, "notifications", "message", sentMessageID); code != 1 || stdout != "" || !strings.Contains(stderr, "INTERNAL") {
		t.Errorf("text: exit %d, stdout %q, stderr %q; want invalid response without output", code, stdout, stderr)
	}
}
