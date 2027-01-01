package dispatcher

import (
	"bytes"
	"context"
	"fmt"
	"io"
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
	service := providerService(t)
	return service.Store, providerClient(t, service, principal)
}

func providerService(t *testing.T) *Service {
	t.Helper()
	queue, url := testStoreWithURL(t, 5)
	for _, id := range []string{"a", "b", "closed"} {
		if _, err := createSession(queue, t.Context(), id, environmentUID, &sessionpb.SessionSpec{}, nil); err != nil {
			t.Fatal(err)
		}
	}
	return &Service{IdentityNames: identityNames(testExecutionIdentity()), Store: queue, Hub: testwakeups.NewHub(t, url, store.ProviderNotifyChannel), WatchLease: time.Minute, DispatcherServices: sets.New[string]()}
}

func providerClient(t *testing.T, service *Service, principal string) dispatcherpb.SessionDispatcherServiceClient {
	t.Helper()
	rule, err := auth.Services([]string{peertls.GitHubObserverURI, peertls.ActionsURI, peertls.ThreadsURI})
	if err != nil {
		t.Fatal(err)
	}
	conn := grpcmethods.ServeTLSWithTimeout(t, 0, peertls.SessionDispatcherURI, ProviderMethods(rule), func(server *grpc.Server) {
		dispatcherpb.RegisterSessionDispatcherServiceServer(server, service)
	}, principal)
	return dispatcherpb.NewSessionDispatcherServiceClient(grpcmethods.AsCaller(conn, principal))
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

func TestThreadEditDuringCheckBurst(t *testing.T) {
	t.Run("before read", func(t *testing.T) { replayCheckBurst(t, true) })
	t.Run("between read and acknowledgement", func(t *testing.T) { replayCheckBurst(t, false) })
}

func replayCheckBurst(t *testing.T, editBeforeRead bool) {
	ctx := t.Context()
	service := providerService(t)
	service.DispatcherServices.Insert(peertls.AppURI)
	queue := service.Store
	app := appDispatcherClient(t, service)
	github := providerClient(t, service, peertls.GitHubObserverURI)
	threads := providerClient(t, service, peertls.ThreadsURI)
	checks := providerWatch(t, queue, "a", "github", githubAssignment)
	edits := providerWatch(t, queue, "a", "threads", peertls.ThreadsURI)
	providerAccept(t, github, checks)
	start := providerAccept(t, threads, edits)
	ack := func(through int64) *dispatcherpb.Mailbox {
		t.Helper()
		resp, err := app.AcknowledgeMailbox(ctx, &dispatcherpb.AcknowledgeMailboxRequest{SessionId: "a", ThroughCursor: through})
		if err != nil || resp.GetMailbox().GetAcknowledged() != through {
			t.Fatalf("acknowledge through %d: %v %v", through, resp, err)
		}
		return resp.Mailbox
	}
	inbox := ack(start).MailboxId // Skip the subscription decisions.

	// Pin the arrival times so both runs have the same quiet window regardless of RPC latency.
	epoch := time.Unix(1700000000, 0)
	deliver := func(at time.Duration, client dispatcherpb.SessionDispatcherServiceClient, provider, id, key, payload string) int64 {
		t.Helper()
		resp, err := client.DeliverProviderObservation(ctx, &dispatcherpb.DeliverProviderObservationRequest{
			Provider: provider, SubscriptionIds: []string{id}, SourceEventKey: key, Payload: []byte(payload),
		})
		if err != nil || len(resp.GetDeliveries()) != 1 || resp.Deliveries[0].Outcome != dispatcherpb.ProviderDelivery_OUTCOME_DELIVERED {
			t.Fatalf("deliver %s: %v %v", key, resp, err)
		}
		cursor := resp.Deliveries[0].Cursor
		if _, err := queue.DB.ExecContext(ctx, "UPDATE mailbox_delivery SET created_at = $1 WHERE session_id = 'a' AND cursor = $2", epoch.Add(at), cursor); err != nil {
			t.Fatal(err)
		}
		return cursor
	}
	debounce := store.NoticeDebounce{Quiet: 2 * time.Second, MaxWait: 10 * time.Second, BatchableMaxWait: 30 * time.Second}
	prepare := func(at time.Duration) *store.MailboxNotice {
		t.Helper()
		if _, err := queue.PrepareDueMailboxNotices(ctx, epoch.Add(at), debounce, testStoreCaller()); err != nil {
			t.Fatal(err)
		}
		notice, err := queue.LatestMailboxNotice(ctx, "a")
		if err != nil {
			t.Fatal(err)
		}
		return notice
	}
	wantPrompt := func(notice *store.MailboxNotice, after, through int64) {
		t.Helper()
		if notice == nil {
			t.Fatalf("missing notice for (%d, %d]", after, through)
		}
		dispatch, err := queue.GetDispatch(ctx, notice.CommandID)
		if err != nil {
			t.Fatal(err)
		}
		want := fmt.Sprintf(`Agentplane inbox notice: {"inbox_id":"%s","acknowledged_at_preparation":%d,"through_at_preparation":%d}`, inbox, after, through)
		if got := dispatch.Command.GetSubmitInput().GetText(); got != want {
			t.Fatalf("prompt = %q, want %q", got, want)
		}
	}
	read := func(after int64, keys ...string) int64 {
		t.Helper()
		resp, err := app.ReadMailbox(ctx, &dispatcherpb.ReadMailboxRequest{SessionId: "a", AfterCursor: after})
		if err != nil || len(resp.GetEntries()) != len(keys) {
			t.Fatalf("read after %d, want %v: %v %v", after, keys, resp, err)
		}
		for i, key := range keys {
			if resp.Entries[i].GetEvent().GetSourceEventKey() != key {
				t.Fatalf("entry %d = %v, want %q", i, resp.Entries[i], key)
			}
		}
		return resp.Entries[len(keys)-1].Cursor
	}

	deliver(0, github, "github", checks, "check:build", "build passed")
	lastCheck := deliver(time.Second, github, "github", checks, "check:test", "tests passed")
	if early := prepare(2 * time.Second); early != nil {
		t.Fatalf("second check did not extend the quiet window: %+v", early)
	}
	first := prepare(3 * time.Second)
	wantPrompt(first, start, lastCheck)
	owner := claimSessionOwner(t, queue, "a")
	if settled, err := queue.Settle(ctx, first.CommandID, owner, []dispatcherpb.DeliveryState{store.QueueState}, store.AdmittedState, "", nil); err != nil || settled == nil {
		t.Fatalf("admit notice: %v %v", settled, err)
	}

	// The prompt is a snapshot, not an upper bound on the read. Acknowledge
	// only the entries actually returned, even if a newer one has arrived.
	edit := func() int64 {
		return deliver(4*time.Second, threads, "threads", edits, "thread:example:2", "message edited")
	}
	if editBeforeRead {
		edit()
		ack(read(start, "check:build", "check:test", "thread:example:2"))
		if next := prepare(6 * time.Second); next == nil || next.CommandID != first.CommandID {
			t.Fatalf("expected only the original prompt, latest notice: %+v", next)
		}
		return
	}
	seen := read(start, "check:build", "check:test")
	correction := edit()
	ack(seen)
	wantPrompt(prepare(6*time.Second), seen, correction)
	ack(read(seen, "thread:example:2"))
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
	r.Provider = "actions"
	delivered, err := actions.DeliverProviderObservation(ctx, r)
	if err != nil || len(delivered.GetDeliveries()) != 1 ||
		delivered.GetDeliveries()[0].GetOutcome() != dispatcherpb.ProviderDelivery_OUTCOME_DELIVERED {
		t.Fatalf("provider delivery: %v, %v", delivered, err)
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

func TestProviderWatchReconnectOnPlannedEnd(t *testing.T) {
	for _, reason := range []string{"lease expiry", "dispatcher drain"} {
		t.Run(reason, func(t *testing.T) {
			service := providerService(t)
			drain, stop := context.WithCancel(t.Context())
			defer stop()
			service.ProviderWatchDrain = drain
			if reason == "lease expiry" {
				service.WatchLease = 200 * time.Millisecond
			}
			client := providerClient(t, service, peertls.GitHubObserverURI)
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			stream, err := client.WatchProviderSubscriptions(ctx, &dispatcherpb.WatchProviderSubscriptionsRequest{Provider: "github"})
			if err != nil {
				t.Fatal(err)
			}
			frame, err := stream.Recv()
			if reason == "dispatcher drain" {
				if err != nil || frame.GetCaughtUp() == nil {
					t.Fatalf("before drain: frame = %v, error = %v", frame, err)
				}
				stop()
			}
			// Lease expiry can win before the first snapshot on a busy runner.
			if err == nil && frame.GetCaughtUp() != nil {
				frame, err = stream.Recv()
			}
			if err != nil || frame.GetReconnectRequired() == nil {
				t.Fatalf("planned end: frame = %v, error = %v", frame, err)
			}
			if frame, err := stream.Recv(); err != io.EOF {
				t.Fatalf("after reconnect frame: frame = %v, error = %v; want EOF", frame, err)
			}
		})
	}
}

func TestProviderWatchClientCancellationIsNotPlanned(t *testing.T) {
	service := providerService(t)
	client := providerClient(t, service, peertls.GitHubObserverURI)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	stream, err := client.WatchProviderSubscriptions(ctx, &dispatcherpb.WatchProviderSubscriptionsRequest{Provider: "github"})
	if err != nil {
		t.Fatal(err)
	}
	if frame, err := stream.Recv(); err != nil || frame.GetCaughtUp() == nil {
		t.Fatalf("initial frame = %v, error = %v", frame, err)
	}
	cancel()
	if frame, err := stream.Recv(); status.Code(err) != codes.Canceled {
		t.Fatalf("after cancellation: frame = %v, error = %v; want Canceled", frame, err)
	}
}

func TestProviderBatchingDeadlines(t *testing.T) {
	const (
		batch  = dispatcherpb.BatchingClass_BATCHING_CLASS_BATCHABLE
		normal = dispatcherpb.BatchingClass_BATCHING_CLASS_DEFAULT
	)
	type arrival struct {
		second int
		class  dispatcherpb.BatchingClass
	}
	for _, tc := range []struct {
		name   string
		events []arrival
		due    int
	}{
		{"batchable quiet", []arrival{{0, batch}, {1, batch}}, 16},
		{"mixed review deadline", []arrival{{0, batch}, {1, normal}, {2, batch}}, 3},
		{"batchable cap", []arrival{{0, batch}, {12, batch}, {24, batch}}, 30},
		{"default cap", []arrival{{0, normal}, {1, normal}, {2, normal}, {3, normal}, {4, normal}, {5, normal}, {6, normal}, {7, normal}, {8, normal}, {9, normal}, {9, batch}}, 10},
		{"old provider", []arrival{{0, 0}}, 2},
		{"future class", []arrival{{0, 99}}, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			queue, client := providerFixture(t)
			id := providerWatch(t, queue, "a", "github", githubAssignment)
			start := providerAccept(t, client, id)
			if _, err := queue.AcknowledgeMailbox(ctx, "a", start, testStoreCaller()); err != nil {
				t.Fatal(err)
			}
			epoch := time.Unix(1700000000, 0)
			at := func(second int) time.Time { return epoch.Add(time.Duration(second) * time.Second) }
			var through int64
			for i, e := range tc.events {
				req := &dispatcherpb.DeliverProviderObservationRequest{Provider: "github", SourceEventKey: fmt.Sprintf("event:%d", i), Payload: []byte("fact"), SubscriptionIds: []string{id}, BatchingClass: e.class}
				result, err := client.DeliverProviderObservation(ctx, req)
				if err != nil || len(result.GetDeliveries()) != 1 {
					t.Fatalf("delivery: %v %v", result, err)
				}
				through = result.Deliveries[0].Cursor
				if _, err := queue.DB.ExecContext(ctx, "UPDATE mailbox_delivery SET created_at = $1 WHERE session_id = 'a' AND cursor = $2", at(e.second), through); err != nil {
					t.Fatal(err)
				}
				// A replay by an older provider cannot reset the original class.
				req.BatchingClass = 0
				if retry, err := client.DeliverProviderObservation(ctx, req); err != nil || !proto.Equal(result, retry) {
					t.Fatalf("retry: %v %v", retry, err)
				}
			}
			debounce := store.NoticeDebounce{Quiet: 2 * time.Second, BatchableQuiet: 15 * time.Second, MaxWait: 10 * time.Second, BatchableMaxWait: 30 * time.Second}
			due := at(tc.due)
			before := due.Add(-time.Millisecond)
			s, err := queue.GetMailboxStatus(ctx, "a", before, debounce, testStoreCaller())
			if err != nil || s.NoticeDueAt == nil || !s.NoticeDueAt.Equal(due) || s.Unannounced != int64(len(tc.events)) {
				t.Fatalf("status: %+v %v, want deadline %v", s, err, due)
			}
			if next, err := queue.PrepareDueMailboxNotices(ctx, before, debounce, testStoreCaller()); err != nil || !next.Equal(due) {
				t.Fatalf("next: %v %v, want %v", next, err, due)
			}
			if _, err := queue.PrepareDueMailboxNotices(ctx, due, debounce, testStoreCaller()); err != nil {
				t.Fatal(err)
			}
			if notice, err := queue.LatestMailboxNotice(ctx, "a"); err != nil || notice == nil || notice.ThroughCursor != through {
				t.Fatalf("expected one combined notice through %d, got %+v %v", through, notice, err)
			}
		})
	}
}
