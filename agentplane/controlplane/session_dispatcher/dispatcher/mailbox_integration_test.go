package dispatcher

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/api/environmentpb"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/client/access"
	dispatcherpb "github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/api/session_dispatcherpb"
	"github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/internal/store"
	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	workloadauthtesting "github.com/agentydragon/ducktape/agentplane/identity/auth/testing"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	"github.com/agentydragon/ducktape/agentplane/policy/api/policypb"
	resourcepb "github.com/agentydragon/ducktape/agentplane/policy/api/resourcev1"
	"github.com/agentydragon/ducktape/agentplane/policy/client/inboxaccess"
	policyservicetesting "github.com/agentydragon/ducktape/agentplane/policy/testing/policyservice"
	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"
	sessionpb "github.com/agentydragon/ducktape/agentplane/proto/session"
	"github.com/agentydragon/ducktape/agentplane/testing/grpcmethods"
	"github.com/agentydragon/ducktape/agentplane/testing/kubeapiserver"
	testwakeups "github.com/agentydragon/ducktape/agentplane/testing/wakeups"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"k8s.io/apimachinery/pkg/util/sets"
)

func TestMailboxRPCsAppendWatchAcknowledge(t *testing.T) {
	queueStore, databaseURL := testStoreWithURL(t, 5)
	hub := testwakeups.NewHub(t, databaseURL, store.MailboxNotifyChannel)
	if _, err := createSession(queueStore, admitted(t), "test-mailbox-session", "test-mailbox-environment", environmentUID, &sessionpb.SessionSpec{}, nil); err != nil {
		t.Fatal(err)
	}
	service := &Service{Store: queueStore, Hub: hub, WatchLease: time.Minute, MailboxNoticeDebounce: store.NoticeDebounce{Quiet: time.Hour, MaxWait: 2 * time.Hour}, MailboxLimits: store.MailboxLimits{MessageBodyBytes: 1024, UnacknowledgedMessagesPerSender: 4}, DispatcherServices: sets.New(peertls.AppURI)}
	service.LookupSenderIdentity = func(uid string) (auth.Identity, bool, error) {
		return auth.Identity{Name: "sender", UID: uid}, true, nil
	}
	rule, err := auth.Services([]string{peertls.AppURI})
	if err != nil {
		t.Fatal(err)
	}
	connection := grpcmethods.ServeTLSWithTimeout(t, 0, peertls.SessionDispatcherURI, Methods(rule), func(server *grpc.Server) {
		dispatcherpb.RegisterSessionDispatcherServiceServer(server, service)
	}, peertls.AppURI)
	client := dispatcherpb.NewSessionDispatcherServiceClient(grpcmethods.AsCaller(connection, peertls.AppURI))
	ctx := t.Context()
	const session = "test-mailbox-session"

	stream, err := client.FollowMailbox(ctx, &dispatcherpb.FollowMailboxRequest{SessionId: session})
	if err != nil {
		t.Fatal(err)
	}
	if frame, err := stream.Recv(); err != nil || frame.GetCaughtUp() == nil {
		t.Fatalf("empty mailbox first frame: %v %v", frame, err)
	}
	appended, err := client.AppendMailboxEvent(ctx, &dispatcherpb.AppendMailboxEventRequest{SessionId: session, Event: &dispatcherpb.MailboxEvent{
		Provider: "github", SourceEventKey: "delivery-1", SubscriptionIds: []string{"sub-1"}, Payload: []byte("payload"),
	}})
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
	sent, err := client.AppendMailboxMessage(ctx, &dispatcherpb.AppendMailboxMessageRequest{SessionId: session, Message: &dispatcherpb.MailboxMessage{
		Sender:                &identitypb.Identity{Name: "sender", Uid: "00000000-0000-4000-8000-00000000b001"},
		SenderEnvironmentName: "sender-environment",
		IdempotencyKey:        "k1", Body: "hello", FromSession: &label,
	}})
	if message := sent.GetEntry().GetMessage(); err != nil || sent.GetEntry().GetCursor() != 2 || message.GetMessageId() == "" ||
		message.GetSenderEnvironmentName() != "sender-environment" || message.GetSenderEnvironmentUid() != "" {
		t.Fatalf("append message: %v %v", sent, err)
	}
	// Upgraded callers can recover a historical message without backfilling
	// an Environment UID or changing the original sender labels.
	replayed, err := client.AppendMailboxMessage(ctx, &dispatcherpb.AppendMailboxMessageRequest{SessionId: session, Message: &dispatcherpb.MailboxMessage{
		Sender:               &identitypb.Identity{Uid: sent.GetEntry().GetMessage().GetSender().GetUid()},
		SenderEnvironmentUid: "new-box", IdempotencyKey: "k1", Body: "hello", FromSession: &label,
	}})
	if err != nil || !proto.Equal(replayed, sent) {
		t.Fatalf("legacy receipt: %v %v", replayed, err)
	}
	if entry := nextEntry(); entry.GetMessage().GetBody() != "hello" || entry.GetMessage().GetFromSession() != label {
		t.Fatalf("live message frame: %v", entry)
	}

	ahead, err := client.FollowMailbox(ctx, &dispatcherpb.FollowMailboxRequest{SessionId: session, AfterCursor: 3})
	if err != nil {
		t.Fatal(err)
	}
	if frame, err := ahead.Recv(); status.Code(err) != codes.OutOfRange {
		t.Fatalf("follow after a cursor past the last entry: %v %v", frame, err)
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
	hub := testwakeups.NewHub(t, databaseURL, store.MailboxNotifyChannel, store.NotifyChannel)
	const session = "test-notice-session"
	if _, err := createSession(queueStore, admitted(t), session, "test-notice-environment", environmentUID, &sessionpb.SessionSpec{}, nil); err != nil {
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
		if _, err := queueStore.AppendMailboxMessage(ctx, session, store.MailboxMessage{
			SenderIdentityName: "sender", SenderIdentityUID: "00000000-0000-4000-8000-00000000b001",
			SenderEnvironmentName: "sender-sandbox", IdempotencyKey: key, Body: "x",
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
	hub := testwakeups.NewHub(t, databaseURL, store.MailboxNotifyChannel, store.NotifyChannel)
	const session = "test-status-session"
	if _, err := createSession(queueStore, admitted(t), session, "test-status-environment", environmentUID, &sessionpb.SessionSpec{}, nil); err != nil {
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
		dispatcherpb.RegisterSessionDispatcherServiceServer(server, service)
	}, peertls.AppURI)
	client := dispatcherpb.NewSessionDispatcherServiceClient(grpcmethods.AsCaller(connection, peertls.AppURI))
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
	if _, err := queueStore.AppendMailboxMessage(t.Context(), session, store.MailboxMessage{
		SenderIdentityName: "sender", SenderIdentityUID: "00000000-0000-4000-8000-00000000b001",
		SenderEnvironmentName: "sender-sandbox", IdempotencyKey: "a", Body: "x",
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

func TestServiceMailboxSenderUIDs(t *testing.T) {
	ctx := admitted(t)
	const session = "test-service-sender"
	s, _ := testStoreWithURL(t, 5)
	if _, err := createSession(s, ctx, session, "test-recipient", environmentUID, &sessionpb.SessionSpec{}, nil); err != nil {
		t.Fatal(err)
	}
	const senderUID = "00000000-0000-4000-8000-00000000b001"
	service := &Service{
		Store: s, DispatcherServices: sets.New(peertls.AppURI),
		MailboxLimits: store.MailboxLimits{MessageBodyBytes: 1024, UnacknowledgedMessagesPerSender: 1},
		LookupSenderIdentity: func(uid string) (auth.Identity, bool, error) {
			return auth.Identity{Name: "sender", UID: senderUID}, uid == senderUID, nil
		},
		LookupSenderEnvironment: func(uid string) (string, bool, error) {
			return "sender-box", uid == "box-uid", nil
		},
	}
	send := func(sender *identitypb.Identity, name, uid, key string) (*dispatcherpb.MailboxEntry, error) {
		response, err := service.AppendMailboxMessage(ctx, &dispatcherpb.AppendMailboxMessageRequest{
			SessionId: session, Message: &dispatcherpb.MailboxMessage{
				Sender: sender, SenderEnvironmentName: name, SenderEnvironmentUid: uid,
				IdempotencyKey: key, Body: "hello",
			},
		})
		return response.GetEntry(), err
	}
	uid := &identitypb.Identity{Uid: senderUID}
	legacy := &identitypb.Identity{Name: "sender", Uid: senderUID}
	wrong := &identitypb.Identity{Name: "wrong", Uid: senderUID}
	service.DispatcherServices.Delete(peertls.AppURI)
	if _, err := send(uid, "", "box-uid", "k"); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("unprivileged sender: %v", err)
	}
	service.DispatcherServices.Insert(peertls.AppURI)
	if _, err := send(&identitypb.Identity{Name: "sender"}, "", "box-uid", "k"); status.Code(err) != codes.InvalidArgument {
		t.Fatalf("missing sender UID: %v", err)
	}
	if _, err := send(uid, "", "", "k"); status.Code(err) != codes.InvalidArgument {
		t.Fatalf("missing Environment: %v", err)
	}
	for _, tc := range []struct {
		sender    *identitypb.Identity
		name, uid string
	}{
		{wrong, "", "box-uid"},
		{uid, "wrong", "box-uid"},
		{legacy, "sender-box", "replaced"},
		{&identitypb.Identity{Name: "sender", Uid: "replaced"}, "", "box-uid"},
	} {
		if _, err := send(tc.sender, tc.name, tc.uid, "k"); status.Code(err) != codes.FailedPrecondition {
			t.Fatalf("mismatched sender %v: %v", tc, err)
		}
	}
	first, err := send(uid, "", "box-uid", "k")
	if err != nil || first.GetCursor() != 1 || !proto.Equal(first.GetMessage().GetSender(), legacy) ||
		first.GetMessage().GetSenderEnvironmentName() != "sender-box" || first.GetMessage().GetSenderEnvironmentUid() != "box-uid" {
		t.Fatalf("attribution: %v %v", first, err)
	}
	if _, err := send(legacy, "sender-box", "box-uid", "other"); status.Code(err) != codes.ResourceExhausted {
		t.Fatalf("quota: %v", err)
	}
	service.LookupSenderIdentity, service.LookupSenderEnvironment = nil, nil
	for _, ref := range []*identitypb.Identity{uid, legacy} {
		if retry, err := send(ref, "sender-box", "box-uid", "k"); err != nil || !proto.Equal(first, retry) {
			t.Fatalf("retained retry: %v %v", retry, err)
		}
	}
	if retry, err := send(uid, "", "different-box", "k"); err != nil || !proto.Equal(first, retry) {
		t.Fatalf("cross-Environment retry: %v %v", retry, err)
	}
	if _, err := send(wrong, "", "box-uid", "k"); status.Code(err) != codes.AlreadyExists {
		t.Fatalf("conflicting sender: %v", err)
	}
	if _, err := send(uid, "wrong", "box-uid", "k"); status.Code(err) != codes.AlreadyExists {
		t.Fatalf("conflicting Environment label: %v", err)
	}
}

func TestIdentityWorkloadMessagesASessionOnlyWithItsGrant(t *testing.T) {
	api := kubeapiserver.StartForTest(t)
	const policyNamespace = "test-dispatcher-mailbox-send"
	policy := policyservicetesting.New(t, policyNamespace, peertls.SessionDispatcherURI)
	owner := workloadauthtesting.NewWorkload(t, api, policy, caller.Namespace, "mailbox-owner")
	sender := workloadauthtesting.NewWorkload(t, api, policy, caller.Namespace, "mailbox-sender")
	ownerIdentity := &identitypb.Identity{Name: owner.Identity.Name, Uid: string(owner.Identity.UID)}
	ownerEnvironment := EnvironmentSnapshot{Name: owner.Environment.Name, UID: string(owner.Environment.UID)}
	// The recipient's Environment carries the inbox tag the grant names, as staging's inbox groups do.
	const inboxTag = "test-mailbox-group"
	inventory := &authorityInventory{snapshot: ownerEnvironment, identity: ownerIdentity, environment: &environmentpb.EnvironmentDescriptor{
		Name: ownerEnvironment.Name, Uid: ownerEnvironment.UID, IdentityName: new(ownerIdentity.GetName()), IdentityUid: new(ownerIdentity.GetUid()),
		Configuration: &environmentpb.EnvironmentConfiguration{Running: true, InboxTags: []string{inboxTag}},
	}}
	sendRules := inboxaccess.NewRules()
	sendRules.PutIdentity(sender.Identity)
	var policyError error
	queueStore, dial := serveIdentitySVIDsWithPolicy(t, policy, inventory, access.NewIndex(),
		func() error { return policyError }, func(service *Service) {
			service.SendRules = sendRules
			service.MailboxLimits = store.MailboxLimits{MessageBodyBytes: 1024, UnacknowledgedMessagesPerSender: 4}
		})
	const session = "test-mailbox-send-session"
	if _, err := createSessionForCaller(queueStore, t.Context(), session, ownerEnvironment.Name, ownerEnvironment.UID, &sessionpb.SessionSpec{}, nil,
		ownerIdentity, store.IdentityCaller{Identity: ownerIdentity, Proof: store.IdentitySVID{}}); err != nil {
		t.Fatal(err)
	}
	send := func(uri, key string) (*dispatcherpb.AppendMailboxMessageResponse, error) {
		return dial(uri).AppendMailboxMessage(t.Context(), &dispatcherpb.AppendMailboxMessageRequest{
			SessionId: session, Message: &dispatcherpb.MailboxMessage{IdempotencyKey: key, Body: "hello"},
		})
	}

	// The Session's own Identity needs no grant, and its sender comes from its credential.
	own, err := send(owner.URI, "own")
	if err != nil || own.GetEntry().GetMessage().GetSender().GetUid() != ownerIdentity.GetUid() ||
		own.GetEntry().GetMessage().GetSenderEnvironmentName() != owner.Environment.Name || own.GetEntry().GetMessage().GetSenderEnvironmentUid() != string(owner.Environment.UID) {
		t.Fatalf("own Identity's message: %v %v", own, err)
	}
	if _, err := send(sender.URI, "ungranted"); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("another Identity without a grant: %v", err)
	}
	if _, err := dial(owner.URI).AppendMailboxMessage(t.Context(), &dispatcherpb.AppendMailboxMessageRequest{
		SessionId: session, Message: &dispatcherpb.MailboxMessage{IdempotencyKey: "spoof-uid", Body: "hello", SenderEnvironmentUid: string(sender.Environment.UID)},
	}); status.Code(err) != codes.InvalidArgument {
		t.Fatalf("a spoofed sender Environment UID: %v", err)
	}
	// A named sender is refused: the credential is the only sender.
	if _, err := dial(sender.URI).AppendMailboxMessage(t.Context(), &dispatcherpb.AppendMailboxMessageRequest{
		SessionId: session, Message: &dispatcherpb.MailboxMessage{
			IdempotencyKey: "spoof", Body: "hello", Sender: ownerIdentity, SenderEnvironmentName: owner.Environment.Name,
		},
	}); status.Code(err) != codes.InvalidArgument {
		t.Fatalf("a spoofed sender: %v", err)
	}
	sendRules.PutPolicySet(&policypb.PolicySet{
		Identity: &policypb.PolicyResourceIdentity{Name: "mailbox-send", Uid: "00000000-0000-4000-8000-00000000000f"},
		Spec: &resourcepb.PolicySetSpec{Rules: []*resourcepb.Rule{{
			Type: "session_inbox_access", Operations: []string{"send_message"}, Targets: &resourcepb.SandboxTargets{InboxTags: []string{inboxTag}},
		}}},
	})
	sendRules.PutBinding(&policypb.PolicyBinding{
		Identity: &policypb.PolicyResourceIdentity{Name: "mailbox-send"},
		Spec: &resourcepb.PolicyBindingSpec{
			Subject:       &resourcepb.Subject{Selector: &resourcepb.Subject_Identity{Identity: &resourcepb.IdentityRef{Uid: string(sender.Identity.UID)}}},
			PolicySetRefs: []*resourcepb.SetReference{{Uid: "00000000-0000-4000-8000-00000000000f"}},
		},
	})
	granted, err := send(sender.URI, "granted")
	if err != nil || granted.GetEntry().GetMessage().GetSender().GetUid() != string(sender.Identity.UID) {
		t.Fatalf("granted Identity's message: %v %v", granted, err)
	}
	// A notice covers the message, but only the recipient can acknowledge it.
	ctx := t.Context()
	senderClient, recipient := dial(sender.URI), dial(owner.URI)
	messageID := granted.GetEntry().GetMessage().GetMessageId()
	checkSender := func(covered, acknowledged bool) {
		t.Helper()
		status, err := senderClient.GetMailboxMessage(ctx, &dispatcherpb.GetMailboxMessageRequest{MessageId: messageID})
		if err != nil || status.GetMessage().GetSessionId() != session ||
			status.GetMessage().GetCovered() != covered || status.GetMessage().GetAcknowledged() != acknowledged {
			t.Fatalf("sender view: %v %v, want covered=%t acknowledged=%t", status, err, covered, acknowledged)
		}
	}
	checkSender(false, false)
	if _, err := queueStore.PrepareDueMailboxNotices(ctx, time.Now().Add(time.Minute), store.NoticeDebounce{MaxWait: time.Second}, store.ServiceCaller{SPIFFEID: peertls.SessionsURI}); err != nil {
		t.Fatal(err)
	}
	checkSender(true, false)
	read, err := recipient.ReadMailbox(ctx, &dispatcherpb.ReadMailboxRequest{SessionId: session, AfterCursor: own.GetEntry().GetCursor()})
	if err != nil || len(read.GetEntries()) != 1 || read.GetEntries()[0].GetMessage().GetMessageId() != messageID {
		t.Fatalf("recipient inbox: %v %v", read, err)
	}
	checkSender(true, false)
	if _, err := recipient.AcknowledgeMailbox(ctx, &dispatcherpb.AcknowledgeMailboxRequest{
		SessionId: session, ThroughCursor: read.GetEntries()[0].GetCursor(),
	}); err != nil {
		t.Fatal(err)
	}
	checkSender(true, true)

	policyError = errors.New("send rule watch unavailable")
	if _, err := send(sender.URI, "unavailable"); status.Code(err) != codes.Unavailable {
		t.Fatalf("grant check with unavailable policy: %v", err)
	}
	policyError = nil
	// A missing Session is a recipient resolution failure, not a missing command.
	if _, err := dial(sender.URI).AppendMailboxMessage(t.Context(), &dispatcherpb.AppendMailboxMessageRequest{
		SessionId: "test-no-such-session", Message: &dispatcherpb.MailboxMessage{IdempotencyKey: "k", Body: "hello"},
	}); status.Code(err) != codes.NotFound || status.Convert(err).Message() != "message recipient could not be resolved; check the Session ID and confirm that it belongs to the recipient's current Sandbox" {
		t.Fatalf("missing Session: %v", err)
	}
}

func TestMailboxWatchesAsApp(t *testing.T) {
	queueStore, databaseURL := testStoreWithURL(t, 5)
	hub := testwakeups.NewHub(t, databaseURL, store.MailboxNotifyChannel, store.NotifyChannel)
	const session = "test-app-mailbox-session"
	if _, err := createSession(queueStore, admitted(t), session, "test-app-mailbox-environment", environmentUID, &sessionpb.SessionSpec{}, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := queueStore.AppendMailboxEvent(t.Context(), session, store.MailboxEvent{
		Provider: "github", SourceEventKey: "delivery-1", Payload: []byte("payload"),
	}, store.ServiceCaller{SPIFFEID: peertls.AppURI}); err != nil {
		t.Fatal(err)
	}
	service := &Service{
		Store: queueStore, Hub: hub, WatchLease: time.Minute, DispatcherServices: sets.New(peertls.AppURI),
		MailboxNoticeDebounce: store.NoticeDebounce{Quiet: time.Hour, MaxWait: 2 * time.Hour},
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	client := appDispatcherClient(t, service)
	entries, err := client.FollowMailbox(ctx, &dispatcherpb.FollowMailboxRequest{SessionId: session})
	if err != nil {
		t.Fatal(err)
	}
	entry, err := entries.Recv()
	if err != nil {
		t.Fatal(err)
	}
	if entry.GetEntry().GetEvent().GetSourceEventKey() != "delivery-1" || string(entry.GetEntry().GetEvent().GetPayload()) != "payload" {
		t.Fatalf("entries frame: %v", entry)
	}
	statuses, err := client.WatchMailboxStatus(ctx, &dispatcherpb.WatchMailboxStatusRequest{SessionId: session})
	if err != nil {
		t.Fatal(err)
	}
	current, err := statuses.Recv()
	if err != nil {
		t.Fatal(err)
	}
	if current.GetStatus().GetMailbox().GetLastCursor() != 1 || current.GetStatus().GetUnannouncedCount() != 1 {
		t.Fatalf("status frame: %v", current)
	}
}
