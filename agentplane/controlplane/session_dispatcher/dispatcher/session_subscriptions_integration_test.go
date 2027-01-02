package dispatcher

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	dispatcherpb "github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/api/session_dispatcherpb"
	"github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/internal/store"
	harnesshostpb "github.com/agentydragon/ducktape/agentplane/harness_host/harnesshostpb"
	"github.com/agentydragon/ducktape/agentplane/policy/api/policypb"
	resourcepb "github.com/agentydragon/ducktape/agentplane/policy/api/resourcev1"
	"github.com/agentydragon/ducktape/agentplane/policy/client/sessionaccess"
	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"
	sessionpb "github.com/agentydragon/ducktape/agentplane/proto/session"
	"github.com/agentydragon/ducktape/agentplane/subscriptions/api/notificationspb"
	"github.com/agentydragon/ducktape/agentplane/testing/postgres"
	testwakeups "github.com/agentydragon/ducktape/agentplane/testing/wakeups"
	"github.com/google/uuid"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"
)

func sessionSubscriptionRequest(inbox, target string) *notificationspb.CreateSubscriptionRequest {
	return &notificationspb.CreateSubscriptionRequest{
		SessionId: inbox, IdempotencyKey: "watch",
		Source: &notificationspb.Source{Provider: &notificationspb.Source_Session{Session: &notificationspb.SessionSource{
			SessionId: target, Events: []notificationspb.SessionEventName{notificationspb.SessionEventName_SESSION_EVENT_NAME_STATUS_CHANGED},
		}}},
	}
}

func TestSessionSubscriptionDelivery(t *testing.T) {
	db, url := testStoreWithURL(t, 5)
	applicationName := "sessions-inbox-" + uuid.NewString()
	dsn := postgres.URLWithApplicationName(t, url, applicationName)
	hub := testwakeups.NewHub(t, dsn.String(), store.SessionNotifyChannel, store.ProviderNotifyChannel, store.MailboxNotifyChannel)
	peers := authorityClients(t, db, &authorityInventory{}, hub)
	ctx := t.Context()
	inbox, target := uuid.NewString(), uuid.NewString()
	for _, id := range []string{inbox, target} {
		if _, err := createSessionForCaller(db, ctx, id, environmentUID, &sessionpb.SessionSpec{}, proto.String("private setup script"), peers.owner, testStoreCaller()); err != nil {
			t.Fatal(err)
		}
	}
	client := peers.sameNamedIdentity
	for _, bad := range []string{inbox, "", "bad", uuid.Nil.String(), "AAAAAAAA-AAAA-4AAA-8AAA-AAAAAAAAAAAA"} {
		if _, err := client.CreateSubscription(ctx, sessionSubscriptionRequest(inbox, bad)); status.Code(err) != codes.InvalidArgument {
			t.Fatalf("target %q: %v", bad, err)
		}
	}
	req := sessionSubscriptionRequest(inbox, target)
	if _, err := peers.otherIdentity.CreateSubscription(ctx, req); status.Code(err) != codes.NotFound {
		t.Fatalf("foreign inbox: %v", err)
	}
	created, err := client.CreateSubscription(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	sub := created.GetSubscription()
	changed, stop, err := hub.SubscribeKey(store.MailboxNotifyChannel, inbox)
	if err != nil {
		t.Fatal(err)
	}
	defer stop()
	start := func() func() {
		run, cancel := context.WithCancel(ctx)
		done := make(chan error, 1)
		go func() { done <- peers.service.RunSessionSubscriptions(run) }()
		return func() {
			cancel()
			if err := <-done; !errors.Is(err, context.Canceled) {
				t.Errorf("provider stopped: %v", err)
			}
		}
	}
	// Every delivered snapshot must equal the current authorized read, including
	// timestamps. Only the comparison drops observation times.
	check := func(want int64) {
		t.Helper()
		deadline := time.After(5 * time.Second)
		for {
			box, entries, err := db.MailboxEntriesAfter(ctx, inbox, 0, 20, testStoreCaller())
			if err != nil {
				t.Fatal(err)
			}
			if box.LastCursor >= want {
				if box.LastCursor != want || !strings.HasPrefix(entries[0].Content.(store.MailboxEvent).SourceEventKey, "subscription-decision:") {
					t.Fatalf("mailbox: %+v", entries)
				}
				event := entries[want-1].Content.(store.MailboxEvent)
				if event.Provider != "sessions" || len(event.SubscriptionIDs) != 1 || event.SubscriptionIDs[0] != sub.SubscriptionId || strings.Contains(string(event.Payload), "private setup script") {
					t.Fatalf("event: %+v", event)
				}
				got := new(dispatcherpb.SessionSubscriptionSnapshot)
				if err := protojson.Unmarshal(event.Payload, got); err != nil {
					t.Fatal(err)
				}
				current, err := client.GetSession(ctx, &dispatcherpb.GetSessionRequest{SessionId: target})
				if err != nil || !proto.Equal(got.GetSession(), current.GetSession()) ||
					!slices.Equal(got.GetEvents(), []notificationspb.SessionEventName{notificationspb.SessionEventName_SESSION_EVENT_NAME_STATUS_CHANGED}) {
					t.Fatalf("snapshot %v, read %v: %v", got, current, err)
				}
				return
			}
			select {
			case <-changed:
			case <-deadline:
				t.Fatalf("cursor %d, want %d", box.LastCursor, want)
			}
		}
	}
	stopWorker := start()
	check(2)
	reconnectSessionListener(t, db, hub, applicationName)
	if _, err := peers.component.AppendMailboxEvent(ctx, &dispatcherpb.AppendMailboxEventRequest{
		SessionId: inbox, Event: &dispatcherpb.MailboxEvent{Provider: "sessions", SourceEventKey: "forged"},
	}); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("external sessions provider: %v", err)
	}
	stopWorker()
	// A restart after a gap uses current state. Repeated observations and
	// timestamp-only writes must not wake the recipient.
	owner, err := db.AcquireActivity(ctx, environmentUID)
	if err != nil {
		t.Fatal(err)
	}
	owner, err = db.BeginActivityEpoch(ctx, owner, true)
	if err != nil {
		t.Fatal(err)
	}
	observed := &harnesshostpb.Session{
		SessionId: target, ActiveTurnId: "turn-1",
		Host: &harnesshostpb.Session_EnvironmentHosted{EnvironmentHosted: &harnesshostpb.EnvironmentHostedSession{Setup: sessionpb.SetupState_SETUP_STATE_RUNNING}},
	}
	record := func() {
		t.Helper()
		if err := db.RecordHostActivity(ctx, owner, map[string]*harnesshostpb.Session{target: observed}); err != nil {
			t.Fatal(err)
		}
	}
	record()
	observed.ActiveTurnId = "turn-2"
	record()
	stopWorker = start()
	check(3)
	stopWorker()
	row, err := db.GetSession(ctx, target)
	if err != nil {
		t.Fatal(err)
	}
	current, err := DescribeSession(row)
	if err != nil {
		t.Fatal(err)
	}
	current.Status.Activity.RecordedAt = timestamppb.New(time.Now().Add(-time.Minute))
	data, err := proto.Marshal(current.Status.Activity)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.DB.ExecContext(ctx, "UPDATE session_record SET activity=$2,updated_at=clock_timestamp() WHERE session_id=$1", target, data); err != nil {
		t.Fatal(err)
	}
	if err := peers.service.reconcileSessionSubscriptions(ctx); err != nil {
		t.Fatal(err)
	}
	if box, err := db.GetMailbox(ctx, inbox, testStoreCaller()); err != nil || box.LastCursor != 3 {
		t.Fatalf("timestamp replay: %v %v", box, err)
	}
	stopWorker = start()
	defer stopWorker()
	observed.ActiveTurnId = ""
	record()
	check(4)
	observed.GetEnvironmentHosted().Setup = sessionpb.SetupState_SETUP_STATE_FAILED
	record()
	check(5)
	if _, err := db.CloseSession(ctx, target, testStoreCaller()); err != nil {
		t.Fatal(err)
	}
	check(6)
	if _, err := db.ReopenSession(ctx, target, testStoreCaller()); err != nil {
		t.Fatal(err)
	}
	check(7)
	if _, err := client.CancelSubscription(ctx, &dispatcherpb.CancelSubscriptionRequest{SessionId: inbox, SubscriptionId: sub.SubscriptionId}); err != nil {
		t.Fatal(err)
	}
	if _, err := db.CloseSession(ctx, target, testStoreCaller()); err != nil {
		t.Fatal(err)
	}
	if err := peers.service.reconcileSessionSubscriptions(ctx); err != nil {
		t.Fatal(err)
	}
	if box, err := db.GetMailbox(ctx, inbox, testStoreCaller()); err != nil || box.LastCursor != 7 {
		t.Fatalf("after cancel: %v %v", box, err)
	}
}

func TestSessionSubscriptionRechecksReadGrant(t *testing.T) {
	db, _ := testStoreWithURL(t, 5)
	peers := authorityClients(t, db, &authorityInventory{}, nil)
	ctx := t.Context()
	inbox, target := uuid.NewString(), uuid.NewString()
	other := &identitypb.Identity{Name: "target-owner", Uid: uuid.NewString()}
	for id, identity := range map[string]*identitypb.Identity{inbox: peers.owner, target: other} {
		if _, err := createSessionForCaller(db, ctx, id, uuid.NewString(), &sessionpb.SessionSpec{}, nil, identity, testStoreCaller()); err != nil {
			t.Fatal(err)
		}
	}
	rules := sessionaccess.NewIndex()
	peers.service.SessionRules = rules
	rules.PutIdentity(other.Uid)
	rules.PutIdentity(peers.owner.Uid)
	set := uuid.NewString()
	rules.PutPolicySet(&policypb.PolicySet{Identity: &policypb.PolicyResourceIdentity{Name: "read", Uid: set}, Spec: &resourcepb.PolicySetSpec{Grants: []*resourcepb.Grant{{Permission: &resourcepb.Grant_Session{Session: &resourcepb.SessionAccess{Operations: []resourcepb.SessionAccess_Operation{resourcepb.SessionAccess_OPERATION_READ}, TargetIdentity: &resourcepb.SessionIdentity{Uid: other.Uid}}}}}}})
	grant := func() {
		rules.PutBinding(&policypb.PolicyBinding{Identity: &policypb.PolicyResourceIdentity{Name: "read"}, Spec: &resourcepb.PolicyBindingSpec{
			Subject: &resourcepb.Subject{Selector: &resourcepb.Subject_Identity{Identity: &resourcepb.IdentityRef{Uid: peers.owner.Uid}}}, PolicySetRefs: []*resourcepb.SetReference{{Uid: set}},
		}})
	}
	client := peers.sameNamedIdentity
	req := sessionSubscriptionRequest(inbox, target)
	if _, err := client.CreateSubscription(ctx, req); status.Code(err) != codes.NotFound {
		t.Fatalf("ungranted: %v", err)
	}
	grant()
	if _, err := client.CreateSubscription(ctx, sessionSubscriptionRequest(target, inbox)); status.Code(err) != codes.NotFound {
		t.Fatalf("read granted inbox management: %v", err)
	}
	created, err := client.CreateSubscription(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	sub := created.GetSubscription()
	check := func(want int64) {
		t.Helper()
		if err := peers.service.reconcileSessionSubscriptions(ctx); err != nil {
			t.Fatal(err)
		}
		if box, err := db.GetMailbox(ctx, inbox, testStoreCaller()); err != nil || box.LastCursor != want {
			t.Fatalf("mailbox %v %v, want cursor %d", box, err, want)
		}
	}
	rules.DeleteBinding("read")
	check(0)
	grant()
	check(2)
	rules.DeleteBinding("read")
	if _, err := db.CloseSession(ctx, target, testStoreCaller()); err != nil {
		t.Fatal(err)
	}
	check(2)
	if _, err := client.RenewSubscription(ctx, &dispatcherpb.RenewSubscriptionRequest{Subscription: &dispatcherpb.SubscriptionRef{SessionId: inbox, SubscriptionId: sub.SubscriptionId}, Version: sub.Version}); status.Code(err) != codes.NotFound {
		t.Fatalf("revoked renewal: %v", err)
	}
	grant()
	check(3)
}

func TestSessionSubscriptionInterests(t *testing.T) {
	const (
		started = notificationspb.SessionEventName_SESSION_EVENT_NAME_TURN_STARTED
		ended   = notificationspb.SessionEventName_SESSION_EVENT_NAME_TURN_ENDED
		failed  = notificationspb.SessionEventName_SESSION_EVENT_NAME_FAILED
		closed  = notificationspb.SessionEventName_SESSION_EVENT_NAME_CLOSED
	)
	db, _ := testStoreWithURL(t, 5)
	peers := authorityClients(t, db, &authorityInventory{}, nil)
	ctx := t.Context()
	inbox, target := uuid.NewString(), uuid.NewString()
	for _, id := range []string{inbox, target} {
		if _, err := createSessionForCaller(db, ctx, id, environmentUID, &sessionpb.SessionSpec{}, nil, peers.owner, testStoreCaller()); err != nil {
			t.Fatal(err)
		}
	}
	client := peers.sameNamedIdentity
	req := sessionSubscriptionRequest(inbox, target)
	source := req.GetSource().GetSession()
	source.Events = nil
	if _, err := client.CreateSubscription(ctx, req); status.Code(err) != codes.InvalidArgument {
		t.Fatalf("omitted events: %v", err)
	}
	for _, invalid := range []notificationspb.SessionEventName{0, 1000} {
		source.Events = []notificationspb.SessionEventName{invalid}
		if _, err := client.CreateSubscription(ctx, req); status.Code(err) != codes.InvalidArgument {
			t.Fatalf("invalid event %d: %v", invalid, err)
		}
	}
	source.Events = []notificationspb.SessionEventName{failed, closed, ended, started, ended}
	created, err := client.CreateSubscription(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	wantInterests := []notificationspb.SessionEventName{started, ended, closed, failed}
	if got := created.GetSubscription().GetSource().GetSession().GetEvents(); !slices.Equal(got, wantInterests) {
		t.Fatalf("canonical interests = %v, want %v", got, wantInterests)
	}
	source.Events = wantInterests
	replayed, err := client.CreateSubscription(ctx, req)
	if err != nil || replayed.GetSubscription().GetSubscriptionId() != created.GetSubscription().GetSubscriptionId() {
		t.Fatalf("replay: %v, %v", replayed, err)
	}
	source.Events = []notificationspb.SessionEventName{ended}
	if _, err := client.CreateSubscription(ctx, req); status.Code(err) != codes.AlreadyExists {
		t.Fatalf("changed interests: %v", err)
	}

	var cursor int64
	check := func(want ...notificationspb.SessionEventName) {
		t.Helper()
		if err := peers.service.reconcileSessionSubscriptions(ctx); err != nil {
			t.Fatal(err)
		}
		box, entries, err := db.MailboxEntriesAfter(ctx, inbox, cursor, 20, testStoreCaller())
		if err != nil {
			t.Fatal(err)
		}
		var events []notificationspb.SessionEventName
		for _, entry := range entries {
			event := entry.Content.(store.MailboxEvent)
			if event.SourceEventKey == "subscription-decision:"+created.GetSubscription().GetSubscriptionId() {
				continue
			}
			snapshot := new(dispatcherpb.SessionSubscriptionSnapshot)
			if err := protojson.Unmarshal(event.Payload, snapshot); err != nil {
				t.Fatal(err)
			}
			if snapshot.GetSession().GetSessionId() != target {
				t.Fatalf("wrong Session: %v", snapshot)
			}
			events = append(events, snapshot.GetEvents()...)
		}
		cursor = box.LastCursor
		if !slices.Equal(events, want) {
			t.Fatalf("events %v, want %v", events, want)
		}
		var observed, current int64
		err = db.DB.QueryRowContext(ctx, `
			SELECT watch.observed_version, target.version
			FROM session_subscription watch
			JOIN session_record target ON target.session_id = watch.watched_session_id
			WHERE watch.subscription_id = $1`, created.GetSubscription().GetSubscriptionId()).Scan(&observed, &current)
		if err != nil || observed != current {
			t.Fatalf("checkpoint %d, current %d: %v", observed, current, err)
		}
	}
	check() // Accept and record the baseline without a snapshot.
	owner, err := db.AcquireActivity(ctx, environmentUID)
	if err != nil {
		t.Fatal(err)
	}
	owner, err = db.BeginActivityEpoch(ctx, owner, true)
	if err != nil {
		t.Fatal(err)
	}
	observed := &harnesshostpb.Session{
		SessionId: target,
		Host: &harnesshostpb.Session_EnvironmentHosted{EnvironmentHosted: &harnesshostpb.EnvironmentHostedSession{
			Setup: sessionpb.SetupState_SETUP_STATE_RUNNING,
		}},
	}
	record := func() {
		t.Helper()
		if err := db.RecordHostActivity(ctx, owner, map[string]*harnesshostpb.Session{target: observed}); err != nil {
			t.Fatal(err)
		}
	}
	record()
	check() // Setup running is outside the declared interests.
	observed.ActiveTurnId = "first-turn"
	record()
	check(started)
	if err := db.LoseActivityStream(ctx, owner); err != nil {
		t.Fatal(err)
	}
	check() // Losing the stream does not imply that a turn ended.
	owner, err = db.BeginActivityEpoch(ctx, owner, true)
	if err != nil {
		t.Fatal(err)
	}
	record()
	check() // The same turn did not start again on reconnect.
	observed.PendingCommands++
	record()
	check()
	observed.ActiveTurnId = "next-turn"
	record()
	check(started, ended)
	if err := db.RecordEnvironmentDown(ctx, owner, func(context.Context) (dispatcherpb.SessionActivity_EnvironmentDown_Cause, error) {
		return dispatcherpb.SessionActivity_EnvironmentDown_CAUSE_SUSPENDED, nil
	}); err != nil {
		t.Fatal(err)
	}
	check() // EnvironmentDown is also a gap, not a turn end.
	observed.ActiveTurnId = ""
	observed.GetEnvironmentHosted().Setup = sessionpb.SetupState_SETUP_STATE_FAILED
	record()
	check(ended, failed)
	observed.PendingCommands++
	record()
	check() // The same failure must not fire again on an unrelated change.
	if _, err := db.CloseSession(ctx, target, testStoreCaller()); err != nil {
		t.Fatal(err)
	}
	check(closed)
	check()

	// A new watch receives the existing closure and failure on its first observation.
	if _, err := client.CancelSubscription(ctx, &dispatcherpb.CancelSubscriptionRequest{
		SessionId: inbox, SubscriptionId: created.GetSubscription().GetSubscriptionId(),
	}); err != nil {
		t.Fatal(err)
	}
	req.IdempotencyKey = "watch-terminal"
	source.Events = []notificationspb.SessionEventName{closed, failed}
	created, err = client.CreateSubscription(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	check(closed, failed)
	check()
}
