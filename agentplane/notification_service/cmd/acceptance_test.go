package main

import (
	"context"
	"encoding/json"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"
	"github.com/agentydragon/ducktape/agentplane/testing/eventually"
	"github.com/agentydragon/ducktape/agentplane/testing/grpcserver"

	actionpb "github.com/agentydragon/ducktape/agentplane/action_service/api/contracts/action_servicepb"
	historypb "github.com/agentydragon/ducktape/agentplane/history_service/api/history/history_servicepb"
	"github.com/agentydragon/ducktape/agentplane/notification_service/api/notifications/notificationspb"
	policyapi "github.com/agentydragon/ducktape/agentplane/policy/api/v1alpha1"
	eventpb "github.com/agentydragon/ducktape/agentplane/proto/event"
	eventlogpb "github.com/agentydragon/ducktape/agentplane/proto/event_log"
	sessionpb "github.com/agentydragon/ducktape/agentplane/proto/session"
	dispatcherpb "github.com/agentydragon/ducktape/agentplane/session_dispatcher/dispatcher/api/session/session_dispatcherpb"
	"github.com/google/uuid"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"sigs.k8s.io/controller-runtime/pkg/client"
)

// ownedActions is an Action Service whose requests were each submitted by the Identity that owners names,
// and whose log holds a pending decision and then a denial.
type ownedActions struct {
	actionpb.UnimplementedActionServiceServer
	owners map[string]string
}

func (a ownedActions) GetActionRequest(_ context.Context, request *actionpb.GetActionRequestRequest) (*actionpb.GetActionRequestResponse, error) {
	owner, known := a.owners[request.GetRequestId()]
	if !known {
		return nil, status.Error(codes.NotFound, "test-action-not-found")
	}
	if acceptanceWorkloads == nil {
		return nil, status.Error(codes.NotFound, "test Identity workload is not configured")
	}
	var identity *policyapi.Identity
	switch owner {
	case sandboxName:
		identity = acceptanceWorkloads.sandbox.Identity
	case otherName:
		identity = acceptanceWorkloads.other.Identity
	default:
		return nil, status.Error(codes.NotFound, "test Identity workload is not configured")
	}
	return &actionpb.GetActionRequestResponse{ActionRequest: &actionpb.ActionRequest{
		CallerIdentity: &identitypb.Identity{Name: identity.Name, Uid: string(identity.UID)},
	}}, nil
}

func (a ownedActions) ListActionRequestEvents(_ context.Context, request *actionpb.ListActionRequestEventsRequest) (*actionpb.ListActionRequestEventsResponse, error) {
	if _, known := a.owners[request.GetRequestId()]; !known {
		return nil, status.Error(codes.NotFound, "test-action-not-found")
	}
	response := &actionpb.ListActionRequestEventsResponse{}
	for sequence, state := range []actionpb.ActionState{
		actionpb.ActionState_ACTION_STATE_DECISION_PENDING,
		actionpb.ActionState_ACTION_STATE_DENIED,
	} {
		sequence++
		if int32(sequence) > request.GetAfterSequence() && int32(len(response.Events)) < request.GetLimit() {
			response.Events = append(response.Events, &actionpb.ActionEvent{
				Sequence: int32(sequence), State: state, At: timestamppb.New(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)),
			})
		}
	}
	return response, nil
}

// command is what a Dispatcher was asked to deliver.
type command struct{ expectedSandboxUID, session, id, text string }

// noticeHint is all a notice tells its Session: the inbox to read, and how far it was acknowledged and filled when
// the notice was prepared.
type noticeHint struct {
	InboxID                   string `json:"inbox_id"`
	AcknowledgedAtPreparation int64  `json:"acknowledged_at_preparation"`
	ThroughAtPreparation      int64  `json:"through_at_preparation"`
}

// hint decodes a notice's text, failing the test on anything the hint does not hold.
func hint(t *testing.T, text string) noticeHint {
	t.Helper()
	decoder := json.NewDecoder(strings.NewReader(strings.TrimPrefix(text, "Agentplane inbox notice: ")))
	decoder.DisallowUnknownFields()
	var decoded noticeHint
	if err := decoder.Decode(&decoded); err != nil {
		t.Fatalf("notice %q: %v", text, err)
	}
	return decoded
}

// losingDispatcher stores every command it is sent, and tells the caller of the first that the call failed: the
// command is committed and its response is lost.
type losingDispatcher struct {
	openingDispatcher
	mu        sync.Mutex
	submitted []command
	mailbox   []*dispatcherpb.AppendMailboxEventRequest
}

func (d *losingDispatcher) AppendMailboxEvent(_ context.Context, in *dispatcherpb.AppendMailboxEventRequest) (*dispatcherpb.AppendMailboxEventResponse, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.mailbox = append(d.mailbox, in)
	return &dispatcherpb.AppendMailboxEventResponse{}, nil
}

func (d *losingDispatcher) appended() []*dispatcherpb.AppendMailboxEventRequest {
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([]*dispatcherpb.AppendMailboxEventRequest(nil), d.mailbox...)
}

type openingDispatcher struct {
	dispatcherpb.UnimplementedSessionDispatcherServer
}

func (openingDispatcher) GetSession(ctx context.Context, request *dispatcherpb.GetSessionRequest) (*dispatcherpb.GetSessionResponse, error) {
	if request.GetSessionId() != testSession {
		return nil, status.Error(codes.NotFound, "opening not found")
	}
	return &dispatcherpb.GetSessionResponse{Session: &dispatcherpb.Session{
		SessionId: testSession,
		Identity: &identitypb.Identity{
			Name: acceptanceWorkloads.sandbox.Identity.Name, Uid: string(acceptanceWorkloads.sandbox.Identity.UID),
		},
		Placement: &sessionpb.SessionPlacement{Kind: &sessionpb.SessionPlacement_EnvironmentHosted{EnvironmentHosted: &sessionpb.EnvironmentHostedPlacement{Environment: &sessionpb.ExactEnvironment{Name: sandboxName, Uid: sandboxUID}}}},
	}}, nil
}

func (d *losingDispatcher) SubmitInput(_ context.Context, in *dispatcherpb.SubmitInputRequest) (*dispatcherpb.SubmitInputResponse, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.submitted = append(d.submitted, command{in.GetExpectedSandboxUid(), in.GetSessionId(), in.GetCommandId(), in.GetText()})
	if len(d.submitted) == 1 {
		return nil, status.Error(codes.Unavailable, "test-lost-response")
	}
	return &dispatcherpb.SubmitInputResponse{Dispatch: &dispatcherpb.Dispatch{
		CommandId: in.GetCommandId(), State: dispatcherpb.DeliveryState_DELIVERY_STATE_QUEUED_IN_DISPATCHER,
	}}, nil
}

func (d *losingDispatcher) commands() []command {
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([]command(nil), d.submitted...)
}

// journal is the History of the test Sandbox's one Session: the runner entries a test adds.
type journal struct {
	historypb.UnimplementedHistoryServiceServer
	mu      sync.Mutex
	entries []*eventlogpb.EventEntry
}

func (j *journal) ReadSessionEvents(_ context.Context, in *historypb.ReadSessionEventsRequest) (*historypb.ReadSessionEventsResponse, error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	response := &historypb.ReadSessionEventsResponse{}
	for _, entry := range j.entries {
		response.LastCursor = max(response.LastCursor, entry.GetCursor())
		if entry.GetCursor() > in.GetAfterCursor() && (in.GetLimit() == 0 || len(response.Entries) < int(in.GetLimit())) {
			response.Entries = append(response.Entries, entry)
		}
	}
	return response, nil
}

func (j *journal) GetSessionSummary(_ context.Context, in *historypb.GetSessionSummaryRequest) (*historypb.SessionSummary, error) {
	if in.GetSessionId() != testSession {
		return nil, status.Error(codes.NotFound, "test-unrecorded-session")
	}
	uid := sandboxUID
	return &historypb.SessionSummary{
		SessionId: testSession, Sandbox: &historypb.SandboxRef{Namespace: testNamespace, Name: sandboxName, Uid: &uid},
	}, nil
}

func (j *journal) add(entries ...*eventlogpb.EventEntry) {
	j.mu.Lock()
	defer j.mu.Unlock()
	j.entries = append(j.entries, entries...)
}

// agentGRPC calls a workload RPC as the given Identity and returns the protobuf JSON view used by the CLI.
func agentGRPC(t *testing.T, token string, call func(context.Context) (proto.Message, error)) (codes.Code, map[string]any) {
	t.Helper()
	response, err := call(bearing(t, token))
	if err != nil {
		return status.Code(err), nil
	}
	encoded, err := (protojson.MarshalOptions{EmitUnpopulated: true}).Marshal(response)
	if err != nil {
		t.Fatal(err)
	}
	var decoded map[string]any
	if err := json.Unmarshal(encoded, &decoded); err != nil {
		t.Fatal(err)
	}
	return codes.OK, decoded
}

// at follows object keys and list indexes into decoded JSON.
func at(t *testing.T, document any, path ...any) any {
	t.Helper()
	for _, step := range path {
		switch step := step.(type) {
		case string:
			object, _ := document.(map[string]any)
			value, present := object[step]
			if !present {
				t.Fatalf("no key %q on the way to %v in %v", step, path, document)
			}
			document = value
		case int:
			list, ok := document.([]any)
			if !ok || step >= len(list) {
				t.Fatalf("no element %d on the way to %v in %v", step, path, document)
			}
			document = list[step]
		}
	}
	return document
}

// wake makes the inbox due now, as the passing of its retry delay does. An inbox a worker holds stays its own until
// it releases it.
func wake(t *testing.T, service running) {
	t.Helper()
	for _, query := range []string{
		`UPDATE inbox SET next_attempt = now()`,
		`SELECT pg_notify('agentplane_notification_work', '')`,
	} {
		if _, err := service.db.ExecContext(t.Context(), query); err != nil {
			t.Fatal(err)
		}
	}
}

func runnerEntry(cursor uint64, observation *eventpb.Event) *eventlogpb.EventEntry {
	return &eventlogpb.EventEntry{Cursor: cursor, Event: observation}
}

// An agent follows an Action through gRPC: the service appends the request's events to the Session's mailbox in the
// Dispatcher, and only the owner's request is followed.
func TestAnAgentFollowsAnActionIntoTheSessionsMailbox(t *testing.T) {
	mine, theirs := uuid.NewString(), uuid.NewString()
	actionService := grpcserver.ServeRegistered(t, func(server *grpc.Server) {
		actionpb.RegisterActionServiceServer(server, ownedActions{owners: map[string]string{mine: sandboxName, theirs: otherName}})
	})
	dispatcher, history := &losingDispatcher{}, &journal{}
	historyAddress := grpcserver.ServeRegistered(t, func(s *grpc.Server) { historypb.RegisterHistoryServiceServer(s, history) })
	dispatcherAddress := grpcserver.ServeRegistered(t, func(s *grpc.Server) { dispatcherpb.RegisterSessionDispatcherServer(s, dispatcher) })
	service := start(t, func(c *config) {
		c.Actions.URL = "http://" + actionService
		c.HistoryService.Target, c.SessionDispatcher.Target = historyAddress, dispatcherAddress
		c.NoticeDebounce.QuietSeconds = 0
	})

	subscribeTo := func(request string) *notificationspb.CreateSubscriptionRequest {
		return &notificationspb.CreateSubscriptionRequest{
			SessionId: testSession, IdempotencyKey: "listen",
			Source: &notificationspb.Source{Provider: &notificationspb.Source_Actions{Actions: &notificationspb.ActionsSource{RequestId: request}}},
		}
	}
	// The Sandbox is the owner's alone, and so is the Action request, though the service can read every request.
	if code, _ := agentGRPC(t, otherIdentityToken, func(ctx context.Context) (proto.Message, error) {
		return service.notifications.CreateSubscription(ctx, subscribeTo(mine))
	}); code != codes.NotFound {
		t.Errorf("another account subscribing to the Sandbox = %s, want NOT_FOUND", code)
	}
	if code, _ := agentGRPC(t, identityToken, func(ctx context.Context) (proto.Message, error) {
		return service.notifications.CreateSubscription(ctx, subscribeTo(theirs))
	}); code != codes.PermissionDenied {
		t.Errorf("subscribing to another account's Action request = %s, want PERMISSION_DENIED", code)
	}
	code, created := agentGRPC(t, identityToken, func(ctx context.Context) (proto.Message, error) {
		return service.notifications.CreateSubscription(ctx, subscribeTo(mine))
	})
	if code != codes.OK {
		t.Fatalf("subscribe = %s %v", code, created)
	}
	subscription := at(t, created, "subscription").(map[string]any)
	if subscription["idempotencyKey"] != "listen" || at(t, subscription, "source", "actions", "requestId") != mine ||
		at(t, subscription, "source", "actions", "afterSequence") != float64(0) {
		t.Errorf("subscription = %v", subscription)
	}
	// A subscription without GitHub observations says so, rather than leaving the key out.
	if github, present := subscription["github"]; !present || github != nil {
		t.Errorf("github = %v, present %v; want null", github, present)
	}
	_, replayed := agentGRPC(t, identityToken, func(ctx context.Context) (proto.Message, error) {
		return service.notifications.CreateSubscription(ctx, subscribeTo(mine))
	})
	if at(t, replayed, "subscription", "id") != subscription["id"] || at(t, replayed, "subscription", "inboxId") != subscription["inboxId"] {
		t.Errorf("an identical retry = %v, want the subscription %v", replayed, subscription)
	}

	eventually.Eventually(t, "both events to reach the mailbox", func() bool {
		wake(t, service)
		return len(dispatcher.appended()) >= 2
	})
	var states []any
	for i, appended := range dispatcher.appended() {
		event := appended.GetEvent()
		if appended.GetSessionId() != testSession || event.GetProvider() != "actions" ||
			event.GetSourceEventKey() != mine+":"+strconv.Itoa(i+1) ||
			!reflect.DeepEqual(event.GetSubscriptionIds(), []string{subscription["id"].(string)}) {
			t.Errorf("appended %d = %v, want event %d of request %s for subscription %v", i, appended, i+1, mine, subscription["id"])
		}
		var payload map[string]any
		if err := json.Unmarshal(event.GetPayload(), &payload); err != nil {
			t.Fatal(err)
		}
		states = append(states, payload["state"])
	}
	if !reflect.DeepEqual(states, []any{"decision_pending", "denied"}) {
		t.Errorf("event states = %v, want the Action's two states", states)
	}
}

// grantSend binds a set allowing the Identity to send to the named Sandbox, and waits for the service to report
// the binding ready. The test deletes the binding when it ends, or earlier through the returned object.
func grantSend(t *testing.T, identityName, targetSandbox string) *policyapi.PolicyBinding {
	t.Helper()
	set := &policyapi.PolicySet{
		ObjectMeta: metav1.ObjectMeta{Namespace: testNamespace, Name: identityName + "-send"},
		Spec: policyapi.PolicySetSpec{Rules: []policyapi.Rule{{
			Type: "session_inbox_access", Operations: []string{"send_message"},
			Targets: &policyapi.SandboxTargets{Sandboxes: []policyapi.SandboxTarget{{Name: targetSandbox}}},
		}}},
	}
	binding := &policyapi.PolicyBinding{
		ObjectMeta: metav1.ObjectMeta{Namespace: testNamespace, Name: identityName},
		Spec: policyapi.PolicyBindingSpec{
			Subject:    policyapi.Subject{Identity: &policyapi.IdentityRef{Name: identityName}},
			PolicySets: []string{set.Name},
		},
	}
	for _, object := range []client.Object{set, binding} {
		if err := apiClient.Create(t.Context(), object); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if err := client.IgnoreNotFound(apiClient.Delete(context.Background(), object)); err != nil {
				t.Error(err)
			}
		})
	}
	eventually.Eventually(t, "the binding to be ready", func() bool {
		var current policyapi.PolicyBinding
		if err := apiClient.Get(t.Context(), client.ObjectKeyFromObject(binding), &current); err != nil {
			t.Fatal(err)
		}
		return meta.IsStatusConditionTrue(current.Status.Conditions, "SessionInboxAccessReady")
	})
	return binding
}

// An agent messages another Sandbox's Session over gRPC under a PolicyBinding the service watches:
// the recipient is notified and acknowledges the message, the sender follows it to the acknowledgement, and once
// the binding is gone the sender may send no more, while what it sent before stays the recipient's to read.
func TestAnAgentMessagesASessionItIsGrantedAndFollowsTheMessageToItsAcknowledgement(t *testing.T) {
	dispatcher, history := &losingDispatcher{}, &journal{}
	historyAddress := grpcserver.ServeRegistered(t, func(s *grpc.Server) { historypb.RegisterHistoryServiceServer(s, history) })
	dispatcherAddress := grpcserver.ServeRegistered(t, func(s *grpc.Server) { dispatcherpb.RegisterSessionDispatcherServer(s, dispatcher) })
	service := start(t, func(c *config) {
		c.HistoryService.Target, c.SessionDispatcher.Target = historyAddress, dispatcherAddress
		c.NoticeDebounce.QuietSeconds = 0
	})
	message := func(key string) *notificationspb.SendMessageRequest {
		return &notificationspb.SendMessageRequest{
			SessionId: testSession, IdempotencyKey: key, Body: "Please review the change.",
			FromSession: proto.String("test-from-session"),
		}
	}
	// Warm the watched policy view with a grant for this Session's Identity to a different Sandbox. The sender below
	// has no grant for this destination, and the watch is healthy enough to distinguish denial from unavailability.
	grantSend(t, sandboxName, otherName)
	if code, refused := agentGRPC(t, otherIdentityToken, func(ctx context.Context) (proto.Message, error) {
		return service.notifications.SendMessage(ctx, message("ungranted"))
	}); code != codes.PermissionDenied {
		t.Fatalf("a send without binding grants = %s %v, want PERMISSION_DENIED", code, refused)
	}
	binding := grantSend(t, otherName, sandboxName)
	code, sent := agentGRPC(t, otherIdentityToken, func(ctx context.Context) (proto.Message, error) {
		return service.notifications.SendMessage(ctx, message("review"))
	})
	if code != codes.OK {
		t.Fatalf("send = %s %v", code, sent)
	}
	id := at(t, sent, "message", "id").(string)
	if message, ok := at(t, sent, "message").(map[string]any); ok {
		if _, present := message["destinationRef"]; present {
			t.Errorf("Session-addressed message exposed a Sandbox destination: %v", message["destinationRef"])
		}
	}

	// The recipient Session is told of its inbox and nothing more: neither the notice nor its retry after the lost
	// response carries the message.
	eventually.Eventually(t, "the notice to be submitted twice", func() bool {
		wake(t, service)
		return len(dispatcher.commands()) >= 2
	})
	_, inboxes := agentGRPC(t, identityToken, func(ctx context.Context) (proto.Message, error) {
		return service.notifications.ListInboxes(ctx, &notificationspb.ListInboxesRequest{})
	})
	inboxID := at(t, inboxes, "inboxes", 0, "id").(string)
	for _, notice := range dispatcher.commands() {
		if notice.expectedSandboxUID != "" || notice.session != testSession || hint(t, notice.text).InboxID != inboxID {
			t.Errorf("notice %+v, want one naming inbox %s by Session ID %q without a Sandbox UID", notice, inboxID, testSession)
		}
	}
	receipt := func(id string) map[string]any {
		code, followed := agentGRPC(t, otherIdentityToken, func(ctx context.Context) (proto.Message, error) {
			return service.notifications.GetMessage(ctx, &notificationspb.GetMessageRequest{MessageId: id})
		})
		if code != codes.OK {
			t.Fatalf("get message = %s %v", code, followed)
		}
		return at(t, followed, "message").(map[string]any)
	}
	if got := receipt(id); got["covered"] != true || got["acknowledged"] != false {
		t.Errorf("once notified: %v", got)
	}
	entries := func(afterCursor string) map[string]any {
		after, err := strconv.ParseInt(afterCursor, 10, 64)
		if err != nil {
			t.Fatal(err)
		}
		limit := int32(128)
		_, page := agentGRPC(t, identityToken, func(ctx context.Context) (proto.Message, error) {
			return service.notifications.ReadInbox(ctx, &notificationspb.ReadInboxRequest{SessionId: testSession, AfterCursor: after, Limit: &limit})
		})
		return at(t, page, "entries", 0).(map[string]any)
	}
	acknowledge := func(token string, through any) codes.Code {
		cursor, err := strconv.ParseInt(through.(string), 10, 64)
		if err != nil {
			t.Fatal(err)
		}
		code, _ := agentGRPC(t, token, func(ctx context.Context) (proto.Message, error) {
			return service.notifications.AcknowledgeInbox(ctx, &notificationspb.AcknowledgeInboxRequest{SessionId: testSession, ThroughCursor: cursor})
		})
		return code
	}
	entry := entries("0")
	if at(t, entry, "event", "message", "messageId") != id || at(t, entry, "event", "message", "sender", "name") != otherName ||
		at(t, entry, "payload", "body") != "Please review the change." || at(t, entry, "payload", "from_session") != "test-from-session" {
		t.Errorf("entry = %v", entry)
	}
	// The inbox is the recipient's alone: the sender can neither read nor acknowledge it.
	if code, _ := agentGRPC(t, otherIdentityToken, func(ctx context.Context) (proto.Message, error) {
		limit := int32(128)
		return service.notifications.ReadInbox(ctx, &notificationspb.ReadInboxRequest{SessionId: testSession, Limit: &limit})
	}); code != codes.NotFound {
		t.Errorf("the sender reading the recipient's inbox = %s, want NOT_FOUND", code)
	}
	if code := acknowledge(otherIdentityToken, entry["cursor"]); code != codes.NotFound {
		t.Errorf("the sender acknowledging the recipient's inbox = %s, want NOT_FOUND", code)
	}
	if code := acknowledge(identityToken, entry["cursor"]); code != codes.OK {
		t.Fatalf("acknowledge = %s", code)
	}
	if got := receipt(id); got["acknowledged"] != true {
		t.Errorf("once acknowledged: %v", got)
	}

	code, sent = agentGRPC(t, otherIdentityToken, func(ctx context.Context) (proto.Message, error) {
		return service.notifications.SendMessage(ctx, message("follow-up"))
	})
	if code != codes.OK {
		t.Fatalf("send = %s %v", code, sent)
	}
	followUp := at(t, sent, "message", "id").(string)
	if err := apiClient.Delete(t.Context(), binding); err != nil {
		t.Fatal(err)
	}
	eventually.Eventually(t, "sends to be refused", func() bool {
		code, _ := agentGRPC(t, otherIdentityToken, func(ctx context.Context) (proto.Message, error) {
			return service.notifications.SendMessage(ctx, message("after-revocation"))
		})
		return code == codes.PermissionDenied
	})
	if unread := entries(entry["cursor"].(string)); at(t, unread, "event", "message", "messageId") != followUp {
		t.Fatalf("after the revocation the inbox holds %v, want the unread follow-up", unread)
	} else if code := acknowledge(identityToken, unread["cursor"]); code != codes.OK {
		t.Fatalf("acknowledge the follow-up = %d", code)
	}
	if got := receipt(followUp); got["acknowledged"] != true {
		t.Errorf("the follow-up once acknowledged: %v", got)
	}
}
