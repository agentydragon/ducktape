package dispatcher

import (
	"bytes"
	"context"
	"slices"
	"testing"
	"time"

	testwakeups "github.com/agentydragon/ducktape/agentplane/testing/wakeups"

	dispatcherpb "github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/api/session_dispatcherpb"
	"github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/internal/store"
	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	sessionpb "github.com/agentydragon/ducktape/agentplane/proto/session"
	notificationspb "github.com/agentydragon/ducktape/agentplane/subscriptions/api/notificationspb"
	"github.com/agentydragon/ducktape/agentplane/testing/grpcmethods"
	"github.com/google/uuid"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"k8s.io/apimachinery/pkg/util/sets"
)

func providerFixture(t *testing.T) (*store.Store, dispatcherpb.SessionDispatcherServiceClient) {
	t.Helper()
	return providerFixtureFor(t, peertls.GitHubObserverURI)
}

func providerFixtureFor(t *testing.T, principal string) (*store.Store, dispatcherpb.SessionDispatcherServiceClient) {
	t.Helper()
	queue, url := testStoreWithURL(t, 5)
	for _, id := range []string{"a", "b", "closed"} {
		if _, err := createSession(queue, t.Context(), id, environmentUID, &sessionpb.SessionSpec{}, nil); err != nil {
			t.Fatal(err)
		}
	}
	service := &Service{IdentityNames: identityNames(testExecutionIdentity()), Store: queue, Hub: testwakeups.NewHub(t, url, store.ProviderNotifyChannel), WatchLease: time.Minute, DispatcherServices: sets.New(peertls.GitHubObserverURI, peertls.ActionsURI)}
	rule, err := auth.Services([]string{peertls.GitHubObserverURI, peertls.ActionsURI, peertls.ThreadsURI})
	if err != nil {
		t.Fatal(err)
	}
	conn := grpcmethods.ServeTLSWithTimeout(t, 0, peertls.SessionDispatcherURI, ProviderMethods(rule), func(server *grpc.Server) {
		dispatcherpb.RegisterSessionDispatcherServiceServer(server, service)
	}, principal)
	return queue, dispatcherpb.NewSessionDispatcherServiceClient(grpcmethods.AsCaller(conn, principal))
}

func providerWatch(t *testing.T, queue *store.Store, session, provider, principal string) string {
	t.Helper()
	var id string
	if err := queue.DB.QueryRowContext(t.Context(), `INSERT INTO mailbox_subscription
		(session_id, provider, provider_spiffe_id, source_spec, expires_at)
		VALUES ($1, $2, $3, $4, now()+interval '1 hour') RETURNING subscription_id`, session, provider, principal, []byte{18, 0}).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

func providerAccept(t *testing.T, client dispatcherpb.SessionDispatcherServiceClient, id string) int64 {
	t.Helper()
	receipt, err := client.DecideProviderSubscription(t.Context(), &dispatcherpb.DecideProviderSubscriptionRequest{SubscriptionId: id, Accepted: proto.Bool(true)})
	if err != nil || !receipt.GetAccepted() {
		t.Fatalf("accept %s: %v %v", id, receipt, err)
	}
	return receipt.Cursor
}

func providerSnapshot(t *testing.T, client dispatcherpb.SessionDispatcherServiceClient, provider string) ([]*dispatcherpb.ProviderSubscription, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	stream, err := client.WatchProviderSubscriptions(ctx, &dispatcherpb.WatchProviderSubscriptionsRequest{Provider: provider})
	if err != nil {
		return nil, err
	}
	var rows []*dispatcherpb.ProviderSubscription
	for {
		frame, err := stream.Recv()
		if err != nil {
			return nil, err
		}
		if frame.GetCaughtUp() != nil {
			return rows, nil
		}
		if frame.GetUpsert() == nil {
			t.Fatalf("unexpected opening frame: %v", frame)
		}
		rows = append(rows, frame.GetUpsert())
	}
}

func TestThreadProviderIsolation(t *testing.T) {
	queue, client := providerFixtureFor(t, peertls.ThreadsURI)
	id := providerWatch(t, queue, "a", "threads", peertls.ThreadsURI)
	providerAccept(t, client, id)
	for _, other := range []string{"github", "actions"} {
		if _, err := providerSnapshot(t, client, other); status.Code(err) != codes.PermissionDenied {
			t.Fatalf("cross-provider watch %s: %v", other, err)
		}
	}
	req := &dispatcherpb.DeliverProviderObservationRequest{Provider: "threads", SourceEventKey: "thread:example:1", Payload: []byte("change"), SubscriptionIds: []string{id}}
	first, err := client.DeliverProviderObservation(t.Context(), req)
	if err != nil || first.Deliveries[0].Cursor <= 0 {
		t.Fatalf("first: %v %v", first, err)
	}
	if retry, err := client.DeliverProviderObservation(t.Context(), req); err != nil || !proto.Equal(first, retry) {
		t.Fatalf("delivery retry: %v %v", retry, err)
	}
}

func TestProviderDiscoveryAndDecisions(t *testing.T) {
	queue, client := providerFixture(t)
	ctx := t.Context()
	accepted := providerWatch(t, queue, "a", "github", githubAssignment)
	pending := providerWatch(t, queue, "a", "github", githubAssignment)
	rejected := providerWatch(t, queue, "a", "github", githubAssignment)
	other := providerWatch(t, queue, "a", "github", peertls.AppURI)
	providerWatch(t, queue, "a", "actions", peertls.ActionsURI)
	if _, err := providerSnapshot(t, client, "actions"); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("Observer watching Actions: %v", err)
	}
	if _, err := client.DecideProviderSubscription(ctx, &dispatcherpb.DecideProviderSubscriptionRequest{SubscriptionId: other, Accepted: proto.Bool(true)}); status.Code(err) != codes.NotFound {
		t.Fatalf("other provider decision: %v", err)
	}
	for _, decision := range []*bool{nil, proto.Bool(false)} {
		if _, err := client.DecideProviderSubscription(ctx, &dispatcherpb.DecideProviderSubscriptionRequest{SubscriptionId: rejected, Accepted: decision}); status.Code(err) != codes.InvalidArgument {
			t.Fatalf("incomplete decision: %v", err)
		}
	}
	refuse := &dispatcherpb.DecideProviderSubscriptionRequest{SubscriptionId: rejected, Accepted: proto.Bool(false), Detail: "repository inaccessible"}
	receipt, err := client.DecideProviderSubscription(ctx, refuse)
	if err != nil || receipt.GetAccepted() || receipt.GetDetail() != refuse.Detail || receipt.GetCursor() != 1 {
		t.Fatalf("reject: %v %v", receipt, err)
	}
	retry, err := client.DecideProviderSubscription(ctx, &dispatcherpb.DecideProviderSubscriptionRequest{SubscriptionId: rejected, Accepted: proto.Bool(true)})
	if err != nil || !proto.Equal(receipt, retry) {
		t.Fatalf("decision changed: %v %v", retry, err)
	}
	if cursor := providerAccept(t, client, accepted); cursor != 2 {
		t.Fatalf("cursor %d", cursor)
	}
	ids := []string{pending, accepted}
	slices.Sort(ids)
	rows, err := providerSnapshot(t, client, "github")
	if err != nil || len(rows) != len(ids) {
		t.Fatalf("opening snapshot: %v %v", rows, err)
	}
	for i, id := range ids {
		sub := rows[i]
		if sub.SubscriptionId != id || !proto.Equal(sub.Identity, testExecutionIdentity()) || sub.GetAccepted() != (id == accepted) || !bytes.Equal(sub.SourceSpec, []byte{18, 0}) || !sub.ExpiresAt.AsTime().After(sub.CreatedAt.AsTime()) {
			t.Fatalf("subscription: %v", sub)
		}
	}
	if _, err := queue.CloseSession(ctx, "a", testStoreCaller()); err != nil {
		t.Fatal(err)
	}
	if cursor := providerAccept(t, client, accepted); cursor != 2 {
		t.Fatalf("lost reply after close: cursor %d", cursor)
	}
	if _, err := client.DecideProviderSubscription(ctx, &dispatcherpb.DecideProviderSubscriptionRequest{SubscriptionId: pending, Accepted: proto.Bool(true)}); status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("late decision: %v", err)
	}
	if rows, err := providerSnapshot(t, client, "github"); err != nil || len(rows) != 0 {
		t.Fatalf("closed session: %v %v", rows, err)
	}
}

func TestProviderFanout(t *testing.T) {
	queue, client := providerFixture(t)
	ctx := t.Context()
	watch := func(session string) string {
		return providerWatch(t, queue, session, "github", githubAssignment)
	}
	a1, a2, b, closed := watch("a"), watch("a"), watch("b"), watch("closed")
	expired, pending, rejected := watch("a"), watch("b"), watch("b")
	for _, id := range []string{a1, a2, b, closed, expired} {
		providerAccept(t, client, id)
	}
	if _, err := client.DecideProviderSubscription(ctx, &dispatcherpb.DecideProviderSubscriptionRequest{SubscriptionId: rejected, Accepted: proto.Bool(false), Detail: "inaccessible"}); err != nil {
		t.Fatal(err)
	}
	if _, err := queue.CloseSession(ctx, "closed", testStoreCaller()); err != nil {
		t.Fatal(err)
	}
	if _, err := queue.DB.ExecContext(ctx, `UPDATE mailbox_subscription SET created_at=now()-interval '2 hours', expires_at=now()-interval '1 hour' WHERE subscription_id=$1`, expired); err != nil {
		t.Fatal(err)
	}
	foreign := providerWatch(t, queue, "b", "github", peertls.AppURI)
	actions := providerWatch(t, queue, "b", "actions", peertls.ActionsURI)
	request := &dispatcherpb.DeliverProviderObservationRequest{Provider: "github", SourceEventKey: "comment-1", Payload: []byte{0, 255}, SubscriptionIds: []string{b, a1, pending, closed, expired, rejected, foreign, actions, uuid.NewString()}}
	got, err := client.DeliverProviderObservation(ctx, request)
	if err != nil || len(got.GetDeliveries()) != len(request.SubscriptionIds) {
		t.Fatalf("delivery: %v %v", got, err)
	}
	for i, want := range []dispatcherpb.ProviderDelivery_Outcome{
		dispatcherpb.ProviderDelivery_OUTCOME_DELIVERED, dispatcherpb.ProviderDelivery_OUTCOME_DELIVERED,
		dispatcherpb.ProviderDelivery_OUTCOME_PENDING, dispatcherpb.ProviderDelivery_OUTCOME_CANCELLED,
		dispatcherpb.ProviderDelivery_OUTCOME_EXPIRED, dispatcherpb.ProviderDelivery_OUTCOME_REJECTED,
		dispatcherpb.ProviderDelivery_OUTCOME_NOT_FOUND, dispatcherpb.ProviderDelivery_OUTCOME_NOT_FOUND, dispatcherpb.ProviderDelivery_OUTCOME_NOT_FOUND,
	} {
		d := got.Deliveries[i]
		if d.Outcome != want || d.SubscriptionId != request.SubscriptionIds[i] || (i > 1 && d.Cursor != 0) {
			t.Errorf("delivery %d: %v, want %v", i, d, want)
		}
	}
	if got.Deliveries[0].Cursor != 3 || got.Deliveries[1].Cursor != 4 {
		t.Fatalf("observation did not follow decisions: %v", got)
	}
	// A new match joins the same event, but it must have been accepted before that event.
	late := watch("a")
	providerAccept(t, client, late)
	request.SubscriptionIds = []string{a2, a1, b, late}
	if _, err := queue.CloseSession(ctx, "b", testStoreCaller()); err != nil {
		t.Fatal(err)
	}
	again, err := client.DeliverProviderObservation(ctx, request)
	if err != nil || len(again.GetDeliveries()) != 4 || again.Deliveries[0].Cursor != 4 || again.Deliveries[1].Cursor != 4 || again.Deliveries[2].Cursor != 3 || again.Deliveries[3].Outcome != dispatcherpb.ProviderDelivery_OUTCOME_BEFORE_DECISION {
		t.Fatalf("replay: %v %v", again, err)
	}
	_, entries, err := queue.MailboxEntriesAfter(ctx, "a", 3, 10, testStoreCaller())
	if err != nil || len(entries) != 2 {
		t.Fatalf("mailbox: %v %v", entries, err)
	}
	event := entries[0].Content.(store.MailboxEvent)
	want := []string{a1, a2}
	slices.Sort(want)
	if !slices.Equal(event.SubscriptionIDs, want) || !bytes.Equal(event.Payload, request.Payload) {
		t.Fatalf("merged observation: %v", event)
	}
}

func TestProviderReplayAfterExpiry(t *testing.T) {
	queue, client := providerFixture(t)
	ctx := t.Context()
	id := providerWatch(t, queue, "a", "github", githubAssignment)
	decision := providerAccept(t, client, id)
	request := &dispatcherpb.DeliverProviderObservationRequest{Provider: "github", SourceEventKey: "comment-1", Payload: []byte("payload"), SubscriptionIds: []string{id}}
	// Dispatcher commits the event but the provider loses the reply.
	if _, err := client.DeliverProviderObservation(ctx, request); err != nil {
		t.Fatal(err)
	}
	if _, err := queue.DB.ExecContext(ctx, `UPDATE mailbox_subscription SET created_at=now()-interval '2 hours', expires_at=now()-interval '1 hour' WHERE subscription_id=$1`, id); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		key     string
		outcome dispatcherpb.ProviderDelivery_Outcome
		cursor  int64
	}{
		{"comment-1", dispatcherpb.ProviderDelivery_OUTCOME_DELIVERED, decision + 1},
		{"comment-2", dispatcherpb.ProviderDelivery_OUTCOME_EXPIRED, 0},
	} {
		request.SourceEventKey = tc.key
		got, err := client.DeliverProviderObservation(ctx, request)
		if err != nil || len(got.GetDeliveries()) != 1 || got.Deliveries[0].Outcome != tc.outcome || got.Deliveries[0].Cursor != tc.cursor {
			t.Fatalf("%s after expiry: %v %v", tc.key, got, err)
		}
	}
	if box, err := queue.GetMailbox(ctx, "a", testStoreCaller()); err != nil || box.LastCursor != decision+1 {
		t.Fatalf("unexpected mailbox progress: %v %v", box, err)
	}
}

func TestProviderAtomicRetry(t *testing.T) {
	queue, client := providerFixture(t)
	ctx := t.Context()
	a := providerWatch(t, queue, "a", "github", githubAssignment)
	b := providerWatch(t, queue, "b", "github", githubAssignment)
	providerAccept(t, client, a)
	providerAccept(t, client, b)
	request := &dispatcherpb.DeliverProviderObservationRequest{Provider: "github", SourceEventKey: "comment-2", Payload: []byte("first"), SubscriptionIds: []string{b}}
	if _, err := client.DeliverProviderObservation(ctx, request); err != nil {
		t.Fatal(err)
	}
	// A is written first. The conflict in B must roll back A's entry and cursor.
	request.SubscriptionIds = []string{b, a}
	request.Payload = []byte("changed")
	if _, err := client.DeliverProviderObservation(ctx, request); status.Code(err) != codes.AlreadyExists {
		t.Fatalf("payload conflict: %v", err)
	}
	if box, err := queue.GetMailbox(ctx, "a", testStoreCaller()); err != nil || box.LastCursor != 1 {
		t.Fatalf("partial commit: %v %v", box, err)
	}
	request.Payload = []byte("first")
	reversed := proto.Clone(request).(*dispatcherpb.DeliverProviderObservationRequest)
	slices.Reverse(reversed.SubscriptionIds)
	results := make(chan error, 2)
	for _, req := range []*dispatcherpb.DeliverProviderObservationRequest{request, reversed} {
		go func() {
			response, err := client.DeliverProviderObservation(ctx, req)
			if err == nil && (len(response.GetDeliveries()) != 2 || response.Deliveries[0].Cursor != 2 || response.Deliveries[1].Cursor != 2) {
				t.Errorf("retry: %v", response)
			}
			results <- err
		}()
	}
	for range 2 {
		if err := <-results; err != nil {
			t.Error(err)
		}
	}
	for _, session := range []string{"a", "b"} {
		if box, err := queue.GetMailbox(ctx, session, testStoreCaller()); err != nil || box.LastCursor != 2 {
			t.Fatalf("retry in %s: %v %v", session, box, err)
		}
	}
	request.SourceEventKey = "subscription-decision:" + a
	if _, err := client.DeliverProviderObservation(ctx, request); status.Code(err) != codes.InvalidArgument {
		t.Fatalf("decision key admitted: %v", err)
	}
}

func TestActionsProviderIsolation(t *testing.T) {
	queue, actions := providerFixtureFor(t, peertls.ActionsURI)
	ctx := t.Context()
	other := providerWatch(t, queue, "a", "github", githubAssignment)
	own := providerWatch(t, queue, "b", "actions", peertls.ActionsURI)
	rows, err := providerSnapshot(t, actions, "actions")
	if err != nil || len(rows) != 1 || rows[0].SubscriptionId != own {
		t.Fatalf("discovery: %v %v", rows, err)
	}
	if _, err := providerSnapshot(t, actions, "github"); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("cross-provider watch: %v", err)
	}
	if _, err := actions.DecideProviderSubscription(ctx, &dispatcherpb.DecideProviderSubscriptionRequest{SubscriptionId: other, Accepted: proto.Bool(true)}); status.Code(err) != codes.NotFound {
		t.Fatalf("wrong owner: %v", err)
	}
	providerAccept(t, actions, own)
	if _, err := actions.ReportProviderStatus(ctx, &dispatcherpb.ReportProviderStatusRequest{Subscription: &notificationspb.Subscription{Id: other}}); status.Code(err) != codes.NotFound {
		t.Fatalf("cross-owner status: %v", err)
	}
	if _, err := actions.ReportProviderStatus(ctx, &dispatcherpb.ReportProviderStatusRequest{Subscription: &notificationspb.Subscription{Id: own}}); err != nil {
		t.Fatal(err)
	}
	data, err := queue.ProviderStatuses(ctx, "b", testStoreCaller())
	if err != nil || len(data) != 1 {
		t.Fatalf("status: %d, %v", len(data), err)
	}
	r := &dispatcherpb.DeliverProviderObservationRequest{Provider: "github", SourceEventKey: "x", Payload: []byte("x"), SubscriptionIds: []string{own}}
	if _, err := actions.DeliverProviderObservation(ctx, r); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("cross-provider delivery: %v", err)
	}
}

func TestProviderWatchCrossesPageBoundary(t *testing.T) {
	queue, client := providerFixture(t)
	var ids []string
	for range mailboxReadPage + 1 {
		ids = append(ids, providerWatch(t, queue, "a", "github", githubAssignment))
	}
	slices.Sort(ids)
	rows, err := providerSnapshot(t, client, "github")
	if err != nil || len(rows) != len(ids) {
		t.Fatalf("got %d subscriptions, want %d: %v", len(rows), len(ids), err)
	}
	for i, row := range rows {
		if row.SubscriptionId != ids[i] {
			t.Fatalf("row %d: got %s, want %s", i, row.SubscriptionId, ids[i])
		}
	}
}

func TestWatchProviderSubscriptions(t *testing.T) {
	q, c := providerFixture(t)
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	id := providerWatch(t, q, "a", "github", githubAssignment)
	stream, err := c.WatchProviderSubscriptions(ctx, &dispatcherpb.WatchProviderSubscriptionsRequest{Provider: "github"})
	if err != nil {
		t.Fatal(err)
	}
	recv := func() *dispatcherpb.WatchProviderSubscriptionsResponse {
		t.Helper()
		f, err := stream.Recv()
		if err != nil {
			t.Fatal(err)
		}
		return f
	}
	if f := recv(); f.GetUpsert().GetSubscriptionId() != id {
		t.Fatal(f)
	}
	if f := recv(); f.GetCaughtUp() == nil {
		t.Fatal(f)
	}
	providerAccept(t, c, id)
	if f := recv(); !f.GetUpsert().GetAccepted() {
		t.Fatal(f)
	}
	if _, err := q.DB.ExecContext(ctx, "UPDATE mailbox_subscription SET cancelled_at=now() WHERE subscription_id=$1", id); err != nil {
		t.Fatal(err)
	}
	if f := recv(); f.GetRemovedId() != id {
		t.Fatal(f)
	}
	// Reconnect after missing a new watch. Only the current set should be replayed.
	next := providerWatch(t, q, "b", "github", githubAssignment)
	stream, err = c.WatchProviderSubscriptions(ctx, &dispatcherpb.WatchProviderSubscriptionsRequest{Provider: "github"})
	if err != nil {
		t.Fatal(err)
	}
	if f := recv(); f.GetUpsert().GetSubscriptionId() != next {
		t.Fatal(f)
	}
	if f := recv(); f.GetCaughtUp() == nil {
		t.Fatal(f)
	}
}
