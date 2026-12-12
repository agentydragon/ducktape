package dispatcher

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/environments/access"
	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	workloadauthtesting "github.com/agentydragon/ducktape/agentplane/identity/auth/testing"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	policyapi "github.com/agentydragon/ducktape/agentplane/policy/api/v1alpha1"
	"github.com/agentydragon/ducktape/agentplane/policy/inboxaccess"
	policyservicetesting "github.com/agentydragon/ducktape/agentplane/policy_controller/testing/policyservice"
	"github.com/agentydragon/ducktape/agentplane/postgres/wakeups"
	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"
	sessionpb "github.com/agentydragon/ducktape/agentplane/proto/session"
	dispatcherpb "github.com/agentydragon/ducktape/agentplane/session_dispatcher/dispatcher/api/session/session_dispatcherpb"
	"github.com/agentydragon/ducktape/agentplane/session_dispatcher/internal/store"
	"github.com/agentydragon/ducktape/agentplane/testing/grpcmethods"
	"github.com/agentydragon/ducktape/agentplane/testing/kubeapiserver"
	"github.com/grpc-ecosystem/grpc-gateway/v2/runtime"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/encoding/protojson"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/sets"
)

func TestMailboxRPCsAppendWatchAcknowledge(t *testing.T) {
	queueStore, databaseURL := testStoreWithURL(t, 5)
	hub, err := wakeups.Listen(t.Context(), databaseURL, store.MailboxNotifyChannel)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { hub.Close() })
	if _, err := createSession(queueStore, admitted(t), "test-mailbox-session", "test-mailbox-environment", sandboxUID, &sessionpb.SessionSpec{}, nil); err != nil {
		t.Fatal(err)
	}
	service := &Service{Store: queueStore, Hub: hub, WatchLease: time.Minute, MailboxNoticeDebounce: store.NoticeDebounce{Quiet: time.Hour, MaxWait: 2 * time.Hour}, MailboxLimits: store.MailboxLimits{MessageBodyBytes: 1024, UnacknowledgedMessagesPerSender: 4}, DispatcherServices: sets.New(peertls.AppURI)}
	rule, err := auth.Services([]string{peertls.AppURI})
	if err != nil {
		t.Fatal(err)
	}
	connection := grpcmethods.ServeTLSWithTimeout(t, 0, peertls.SessionDispatcherURI, Methods(rule), func(server *grpc.Server) {
		dispatcherpb.RegisterSessionDispatcherServer(server, service)
	}, peertls.AppURI)
	client := dispatcherpb.NewSessionDispatcherClient(grpcmethods.AsCaller(connection, peertls.AppURI))
	ctx := t.Context()
	const session = "test-mailbox-session"

	stream, err := client.WatchMailbox(ctx, &dispatcherpb.WatchMailboxRequest{SessionId: session})
	if err != nil {
		t.Fatal(err)
	}
	if frame, err := stream.Recv(); err != nil || frame.GetCaughtUp() == nil {
		t.Fatalf("empty mailbox first frame: %v %v", frame, err)
	}
	if _, err := client.AppendMailboxEntry(ctx, &dispatcherpb.AppendMailboxEntryRequest{SessionId: session}); status.Code(err) != codes.InvalidArgument {
		t.Fatalf("missing mailbox content: %v", err)
	}
	appended, err := client.AppendMailboxEntry(ctx, &dispatcherpb.AppendMailboxEntryRequest{SessionId: session, Content: &dispatcherpb.AppendMailboxEntryRequest_Event{Event: &dispatcherpb.MailboxEvent{
		Provider: "github", SourceEventKey: "delivery-1", SubscriptionIds: []string{"sub-1"}, Payload: []byte("payload"),
	}}})
	if err != nil || appended.GetEntry().GetCursor() != 1 {
		t.Fatalf("append event: %v %v", appended, err)
	}
	// CaughtUp checkpoints repeat after each batch; skip them to the next entry.
	nextEntry := func() *dispatcherpb.MailboxEntry {
		t.Helper()
		for {
			frame, err := stream.Recv()
			if err != nil {
				t.Fatal(err)
			}
			if entry := frame.GetEntry(); entry != nil {
				return entry
			}
		}
	}
	if entry := nextEntry(); entry.GetEvent().GetSourceEventKey() != "delivery-1" {
		t.Fatalf("live event frame: %v", entry)
	}
	label := "sender-session"
	sent, err := client.AppendMailboxEntry(ctx, &dispatcherpb.AppendMailboxEntryRequest{SessionId: session, Content: &dispatcherpb.AppendMailboxEntryRequest_Message{Message: &dispatcherpb.MailboxMessage{
		Sender:         &identitypb.Identity{Name: "sender", Uid: "00000000-0000-4000-8000-00000000b001"},
		SenderSandbox:  "sender-sandbox",
		IdempotencyKey: "k1", Body: "hello", FromSession: &label,
	}}})
	if err != nil || sent.GetEntry().GetCursor() != 2 || sent.GetEntry().GetMessage().GetMessageId() == "" {
		t.Fatalf("append message: %v %v", sent, err)
	}
	// During a roll a caller may retry either entry through an older RPC.
	oldEvent, err := client.AppendMailboxEvent(ctx, &dispatcherpb.AppendMailboxEventRequest{
		SessionId: session, Event: appended.GetEntry().GetEvent(),
	})
	if err != nil || oldEvent.GetEntry().GetCursor() != 1 {
		t.Fatalf("legacy event retry: %v %v", oldEvent, err)
	}
	oldMessage, err := client.AppendMailboxMessage(ctx, &dispatcherpb.AppendMailboxMessageRequest{
		SessionId: session, Message: sent.GetEntry().GetMessage(),
	})
	if err != nil || oldMessage.GetEntry().GetMessage().GetMessageId() != sent.GetEntry().GetMessage().GetMessageId() {
		t.Fatalf("legacy message retry: %v %v", oldMessage, err)
	}
	if entry := nextEntry(); entry.GetMessage().GetBody() != "hello" || entry.GetMessage().GetFromSession() != label {
		t.Fatalf("live message frame: %v", entry)
	}

	read, err := client.ReadMailbox(ctx, &dispatcherpb.ReadMailboxRequest{SessionId: session, AfterCursor: 1})
	if err != nil || len(read.GetEntries()) != 1 || read.GetMailbox().GetLastCursor() != 2 {
		t.Fatalf("read after 1: %v %v", read, err)
	}
	acknowledged, err := client.AcknowledgeMailbox(ctx, &dispatcherpb.AcknowledgeMailboxRequest{SessionId: session, ThroughCursor: 2})
	if err != nil || acknowledged.GetMailbox().GetAcknowledged() != 2 {
		t.Fatalf("acknowledge: %v %v", acknowledged, err)
	}
	current, err := client.GetMailboxStatus(ctx, &dispatcherpb.GetMailboxStatusRequest{SessionId: session})
	if err != nil || current.GetStatus().GetMailbox().GetAcknowledged() != 2 || current.GetStatus().GetUnacknowledgedCount() != 0 {
		t.Fatalf("mailbox status: %v %v", current, err)
	}
	sentMessage, err := client.GetMailboxMessage(ctx, &dispatcherpb.GetMailboxMessageRequest{MessageId: sent.GetEntry().GetMessage().GetMessageId()})
	if err != nil || !sentMessage.GetMessage().GetAcknowledged() || sentMessage.GetMessage().GetSessionId() != session {
		t.Fatalf("sent message status: %v %v", sentMessage, err)
	}
	if _, err := client.GetMailboxMessage(ctx, &dispatcherpb.GetMailboxMessageRequest{MessageId: "not-a-uuid"}); status.Code(err) != codes.InvalidArgument {
		t.Fatalf("malformed message ID: %v", err)
	}
	if _, err := client.AcknowledgeMailbox(ctx, &dispatcherpb.AcknowledgeMailboxRequest{SessionId: session, ThroughCursor: 3}); status.Code(err) != codes.OutOfRange {
		t.Fatalf("acknowledge beyond last: %v", err)
	}
	if _, err := client.ReadMailbox(ctx, &dispatcherpb.ReadMailboxRequest{SessionId: "test-no-such-session"}); status.Code(err) != codes.NotFound {
		t.Fatalf("read unknown Session: %v", err)
	}
}

func TestMailboxNoticeWorkerSubmitsOneNoticeForAppendedEntries(t *testing.T) {
	queueStore, databaseURL := testStoreWithURL(t, 5)
	hub, err := wakeups.Listen(t.Context(), databaseURL, store.MailboxNotifyChannel, store.NotifyChannel)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { hub.Close() })
	const session = "test-notice-session"
	if _, err := createSession(queueStore, admitted(t), session, "test-notice-environment", sandboxUID, &sessionpb.SessionSpec{}, nil); err != nil {
		t.Fatal(err)
	}
	worker := &MailboxNoticeWorker{
		Store: queueStore, Hub: hub, Caller: store.ServiceCaller{SPIFFEID: peertls.SessionsURI},
		Debounce: store.NoticeDebounce{Quiet: 20 * time.Millisecond, MaxWait: time.Second},
	}
	ctx, stop := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- worker.Run(ctx) }()
	t.Cleanup(func() {
		stop()
		if err := <-done; !errors.Is(err, context.Canceled) {
			t.Errorf("worker ended with %v", err)
		}
	})
	limits := store.MailboxLimits{MessageBodyBytes: 1024, UnacknowledgedMessagesPerSender: 4}
	for _, key := range []string{"a", "b"} {
		if _, err := queueStore.AppendMailboxEntry(ctx, session, store.MailboxMessage{
			SenderIdentityName: "sender", SenderIdentityUID: "00000000-0000-4000-8000-00000000b001",
			SenderSandbox: "sender-sandbox", IdempotencyKey: key, Body: "x",
		}, limits, store.ServiceCaller{SPIFFEID: peertls.AppURI}); err != nil {
			t.Fatal(err)
		}
	}
	deadline := time.Now().Add(30 * time.Second)
	for {
		notice, err := queueStore.LatestMailboxNotice(ctx, session)
		if err != nil {
			t.Fatal(err)
		}
		if notice != nil && notice.ThroughCursor == 2 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("no notice naming both entries: %+v", notice)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestMailboxStatusWatchResendsOnlyChanges(t *testing.T) {
	queueStore, databaseURL := testStoreWithURL(t, 5)
	hub, err := wakeups.Listen(t.Context(), databaseURL, store.MailboxNotifyChannel, store.NotifyChannel)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { hub.Close() })
	const session = "test-status-session"
	if _, err := createSession(queueStore, admitted(t), session, "test-status-environment", sandboxUID, &sessionpb.SessionSpec{}, nil); err != nil {
		t.Fatal(err)
	}
	service := &Service{
		Store: queueStore, Hub: hub, WatchLease: time.Minute, DispatcherServices: sets.New(peertls.AppURI),
		MailboxLimits:         store.MailboxLimits{MessageBodyBytes: 1024, UnacknowledgedMessagesPerSender: 4},
		MailboxNoticeDebounce: store.NoticeDebounce{Quiet: time.Hour, MaxWait: 2 * time.Hour},
	}
	rule, err := auth.Services([]string{peertls.AppURI})
	if err != nil {
		t.Fatal(err)
	}
	connection := grpcmethods.ServeTLSWithTimeout(t, 0, peertls.SessionDispatcherURI, Methods(rule), func(server *grpc.Server) {
		dispatcherpb.RegisterSessionDispatcherServer(server, service)
	}, peertls.AppURI)
	client := dispatcherpb.NewSessionDispatcherClient(grpcmethods.AsCaller(connection, peertls.AppURI))
	stream, err := client.WatchMailboxStatus(t.Context(), &dispatcherpb.WatchMailboxStatusRequest{SessionId: session})
	if err != nil {
		t.Fatal(err)
	}
	next := func() *dispatcherpb.MailboxStatus {
		t.Helper()
		frame, err := stream.Recv()
		if err != nil {
			t.Fatal(err)
		}
		return frame.GetStatus()
	}
	if first := next(); first.GetWait() != dispatcherpb.MailboxNoticeWait_MAILBOX_NOTICE_WAIT_NONE || first.GetMailbox().GetSessionId() != session {
		t.Fatalf("first frame: %v", first)
	}
	if _, err := queueStore.AppendMailboxEntry(t.Context(), session, store.MailboxMessage{
		SenderIdentityName: "sender", SenderIdentityUID: "00000000-0000-4000-8000-00000000b001",
		SenderSandbox: "sender-sandbox", IdempotencyKey: "a", Body: "x",
	}, service.MailboxLimits, store.ServiceCaller{SPIFFEID: peertls.AppURI}); err != nil {
		t.Fatal(err)
	}
	changed := next()
	if changed.GetUnannouncedCount() != 1 || changed.GetUnacknowledgedCount() != 1 || changed.GetNoticeDueAt() == nil ||
		changed.GetWait() != dispatcherpb.MailboxNoticeWait_MAILBOX_NOTICE_WAIT_DEBOUNCE {
		t.Fatalf("after an append: %v", changed)
	}
	if _, err := client.AcknowledgeMailbox(t.Context(), &dispatcherpb.AcknowledgeMailboxRequest{SessionId: session, ThroughCursor: 1}); err != nil {
		t.Fatal(err)
	}
	if acknowledged := next(); acknowledged.GetUnacknowledgedCount() != 0 || acknowledged.GetMailbox().GetAcknowledged() != 1 {
		t.Fatalf("after the acknowledgement: %v", acknowledged)
	}
}

func TestIdentityWorkloadMessagesASessionOnlyWithItsGrant(t *testing.T) {
	api := kubeapiserver.StartForTest(t)
	const policyNamespace = "test-dispatcher-mailbox-send"
	policy := policyservicetesting.NewFromConfig(t, api.Config, policyNamespace, peertls.SessionDispatcherURI)
	owner := workloadauthtesting.NewIdentityWorkload(t, api, policy, caller.Namespace, "mailbox-owner")
	sender := workloadauthtesting.NewIdentityWorkload(t, api, policy, caller.Namespace, "mailbox-sender")
	ownerIdentity := &identitypb.Identity{Name: owner.Identity.Name, Uid: string(owner.Identity.UID)}
	ownerSandbox := SandboxSnapshot{Name: owner.Sandbox.Name, Namespace: owner.Sandbox.Namespace, UID: string(owner.Sandbox.UID)}
	inventory := &authorityInventory{sandbox: ownerSandbox, identity: ownerIdentity}
	sendRules := inboxaccess.NewRules()
	sendRules.PutIdentity(sender.Identity)
	var policyError error
	queueStore, dial := serveIdentitySVIDsWithPolicy(t, policy, inventory, access.NewIndex(),
		func() error { return policyError }, func(service *Service) {
			service.SendRules = sendRules
			service.MailboxLimits = store.MailboxLimits{MessageBodyBytes: 1024, UnacknowledgedMessagesPerSender: 4}
		})
	const session = "test-mailbox-send-session"
	if _, err := createSessionForCaller(queueStore, t.Context(), session, ownerSandbox.Name, ownerSandbox.UID, &sessionpb.SessionSpec{}, nil,
		ownerIdentity, store.IdentityCaller{Identity: ownerIdentity, Proof: store.IdentitySVID{}}); err != nil {
		t.Fatal(err)
	}
	if _, err := dial(owner.URI).AppendMailboxEntry(t.Context(), &dispatcherpb.AppendMailboxEntryRequest{
		SessionId: session,
		Content:   &dispatcherpb.AppendMailboxEntryRequest_Event{Event: &dispatcherpb.MailboxEvent{Provider: "github", SourceEventKey: "spoof"}},
	}); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("Identity forged a provider event: %v", err)
	}
	send := func(uri, key string) (*dispatcherpb.AppendMailboxEntryResponse, error) {
		return dial(uri).AppendMailboxEntry(t.Context(), &dispatcherpb.AppendMailboxEntryRequest{
			SessionId: session, Content: &dispatcherpb.AppendMailboxEntryRequest_Message{Message: &dispatcherpb.MailboxMessage{IdempotencyKey: key, Body: "hello"}},
		})
	}

	// The Session's own Identity needs no grant, and its sender comes from its credential.
	own, err := send(owner.URI, "own")
	if err != nil || own.GetEntry().GetMessage().GetSender().GetUid() != ownerIdentity.GetUid() ||
		own.GetEntry().GetMessage().GetSenderSandbox() != owner.Sandbox.Name || own.GetEntry().GetMessage().GetSenderSandboxUid() != string(owner.Sandbox.UID) {
		t.Fatalf("own Identity's message: %v %v", own, err)
	}
	if _, err := send(sender.URI, "ungranted"); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("another Identity without a grant: %v", err)
	}
	if _, err := dial(owner.URI).AppendMailboxEntry(t.Context(), &dispatcherpb.AppendMailboxEntryRequest{
		SessionId: session, Content: &dispatcherpb.AppendMailboxEntryRequest_Message{Message: &dispatcherpb.MailboxMessage{IdempotencyKey: "spoof-uid", Body: "hello", SenderSandboxUid: string(sender.Sandbox.UID)}},
	}); status.Code(err) != codes.InvalidArgument {
		t.Fatalf("a spoofed sender Sandbox UID: %v", err)
	}
	// A named sender is refused: the credential is the only sender.
	if _, err := dial(sender.URI).AppendMailboxEntry(t.Context(), &dispatcherpb.AppendMailboxEntryRequest{
		SessionId: session, Content: &dispatcherpb.AppendMailboxEntryRequest_Message{Message: &dispatcherpb.MailboxMessage{
			IdempotencyKey: "spoof", Body: "hello", Sender: ownerIdentity, SenderSandbox: owner.Sandbox.Name,
		}},
	}); status.Code(err) != codes.InvalidArgument {
		t.Fatalf("a spoofed sender: %v", err)
	}
	sendRules.PutPolicySet(&policyapi.PolicySet{
		ObjectMeta: metav1.ObjectMeta{Name: "mailbox-send"},
		Spec: policyapi.PolicySetSpec{Rules: []policyapi.Rule{{
			Type: "session_inbox_access", Operations: []string{"send_message"}, Targets: &policyapi.SandboxTargets{Sandboxes: []policyapi.SandboxTarget{{Name: ownerSandbox.Name}}},
		}}},
	})
	sendRules.PutBinding(&policyapi.PolicyBinding{
		ObjectMeta: metav1.ObjectMeta{Name: "mailbox-send"},
		Spec:       policyapi.PolicyBindingSpec{Subject: policyapi.Subject{Identity: &policyapi.IdentityRef{Name: sender.Identity.Name}}, PolicySets: []string{"mailbox-send"}},
	})
	granted, err := send(sender.URI, "granted")
	if err != nil || granted.GetEntry().GetMessage().GetSender().GetUid() != string(sender.Identity.UID) {
		t.Fatalf("granted Identity's message: %v %v", granted, err)
	}
	policyError = errors.New("send rule watch unavailable")
	if _, err := send(sender.URI, "unavailable"); status.Code(err) != codes.Unavailable {
		t.Fatalf("grant check with unavailable policy: %v", err)
	}
	policyError = nil
	// A missing Session is a recipient resolution failure, not a missing command.
	if _, err := dial(sender.URI).AppendMailboxEntry(t.Context(), &dispatcherpb.AppendMailboxEntryRequest{
		SessionId: "test-no-such-session", Content: &dispatcherpb.AppendMailboxEntryRequest_Message{Message: &dispatcherpb.MailboxMessage{IdempotencyKey: "k", Body: "hello"}},
	}); status.Code(err) != codes.NotFound || status.Convert(err).Message() != "message recipient could not be resolved; check the Session ID and confirm that it belongs to the recipient's current Sandbox" {
		t.Fatalf("missing Session: %v", err)
	}
}

// The operator app follows a mailbox over the generated JSON facade, not a handwritten route.
func TestMailboxWatchesAreServedByTheGeneratedJSONFacade(t *testing.T) {
	queueStore, databaseURL := testStoreWithURL(t, 5)
	hub, err := wakeups.Listen(t.Context(), databaseURL, store.MailboxNotifyChannel, store.NotifyChannel)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { hub.Close() })
	const session = "test-facade-mailbox-session"
	if _, err := createSession(queueStore, admitted(t), session, "test-facade-mailbox-environment", sandboxUID, &sessionpb.SessionSpec{}, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := queueStore.AppendMailboxEntry(t.Context(), session, store.MailboxEvent{
		Provider: "github", SourceEventKey: "delivery-1", Payload: []byte("payload"),
	}, store.MailboxLimits{}, store.ServiceCaller{SPIFFEID: peertls.AppURI}); err != nil {
		t.Fatal(err)
	}
	service := &Service{
		Store: queueStore, Hub: hub, WatchLease: time.Minute, DispatcherServices: sets.New(peertls.AppURI),
		MailboxNoticeDebounce: store.NoticeDebounce{Quiet: time.Hour, MaxWait: 2 * time.Hour},
	}
	rule, err := auth.Services([]string{peertls.AppURI})
	if err != nil {
		t.Fatal(err)
	}
	connection := grpcmethods.ServeTLSWithTimeout(t, 0, peertls.SessionDispatcherURI, Methods(rule), func(server *grpc.Server) {
		dispatcherpb.RegisterSessionDispatcherServer(server, service)
	}, peertls.AppURI)
	mux := runtime.NewServeMux()
	if err := dispatcherpb.RegisterSessionDispatcherHandlerClient(t.Context(), mux, dispatcherpb.NewSessionDispatcherClient(grpcmethods.AsCaller(connection, peertls.AppURI))); err != nil {
		t.Fatal(err)
	}
	httpServer := httptest.NewServer(mux)
	t.Cleanup(httpServer.Close)
	firstFrame := func(path string) json.RawMessage {
		t.Helper()
		response, err := (&http.Client{Timeout: 10 * time.Second}).Get(httpServer.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		defer response.Body.Close()
		if response.StatusCode != http.StatusOK {
			t.Fatalf("%s: HTTP status = %d", path, response.StatusCode)
		}
		var envelope struct {
			Result json.RawMessage `json:"result"`
		}
		if err := json.NewDecoder(response.Body).Decode(&envelope); err != nil {
			t.Fatal(err)
		}
		return envelope.Result
	}
	entry := &dispatcherpb.WatchMailboxResponse{}
	if err := protojson.Unmarshal(firstFrame("/v1/sessions/"+session+"/mailbox/entries:watch?after_cursor=0"), entry); err != nil ||
		entry.GetEntry().GetEvent().GetSourceEventKey() != "delivery-1" || string(entry.GetEntry().GetEvent().GetPayload()) != "payload" {
		t.Fatalf("entries frame: %v %v", entry, err)
	}
	current := &dispatcherpb.WatchMailboxStatusResponse{}
	if err := protojson.Unmarshal(firstFrame("/v1/sessions/"+session+"/mailbox/status:watch"), current); err != nil ||
		current.GetStatus().GetMailbox().GetLastCursor() != 1 || current.GetStatus().GetUnannouncedCount() != 1 {
		t.Fatalf("status frame: %v %v", current, err)
	}
}
