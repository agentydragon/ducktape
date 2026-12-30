package dispatcher

import (
	"context"
	"testing"
	"time"

	dispatcherpb "github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/api/session_dispatcherpb"
	"github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/internal/store"
	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	sessionpb "github.com/agentydragon/ducktape/agentplane/proto/session"
	"github.com/agentydragon/ducktape/agentplane/subscriptions/api/notificationspb"
	"github.com/agentydragon/ducktape/agentplane/testing/grpcmethods"
	testwakeups "github.com/agentydragon/ducktape/agentplane/testing/wakeups"
	"github.com/google/uuid"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"
	"k8s.io/apimachinery/pkg/util/sets"
)

func TestThreadSubscriptionSetup(t *testing.T) {
	db, url := testStoreWithURL(t, 5)
	peers := authorityClients(t, db, &authorityInventory{}, testwakeups.NewHub(t, url, store.MailboxNotifyChannel))
	ctx := authoritySVIDContext(t)
	if _, err := createSessionForCaller(db, ctx, "trial", environmentUID, &sessionpb.SessionSpec{}, nil, peers.owner, testStoreCaller()); err != nil {
		t.Fatal(err)
	}
	r := &dispatcherpb.SetupThreadSubscriptionRequest{SessionId: "trial", ThreadId: uuid.NewString(), ExpectedIdentityUid: "different"}
	if _, err := peers.component.SetupThreadSubscription(ctx, r); status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("wrong owner: %v", err)
	}
	r.ExpectedIdentityUid = peers.owner.Uid
	if _, err := peers.sameNamedIdentity.SetupThreadSubscription(ctx, r); status.Code(err) != codes.Unauthenticated {
		t.Fatalf("non-operator: %v", err)
	}
	setup, err := peers.component.SetupThreadSubscription(ctx, r)
	if err != nil {
		t.Fatal(err)
	}
	sub := setup.Subscription
	if sub.Source.GetThreads().GetThreadId() != r.ThreadId || time.Until(sub.ExpiresAt.AsTime()) < 29*24*time.Hour {
		t.Fatalf("watch: %v", sub)
	}
	if again, err := peers.component.SetupThreadSubscription(ctx, r); err != nil || !proto.Equal(again, setup) {
		t.Fatalf("retry: %v %v", again, err)
	}
	list, err := db.ListProviderSubscriptions(ctx, "threads", uuid.NullUUID{}, 10, store.ServiceCaller{SPIFFEID: peertls.ThreadsURI})
	if err != nil || len(list) != 1 || !store.SameIdentity(list[0].Identity, peers.owner) {
		t.Fatalf("assignment: %v %v", list, err)
	}
}

func TestSubscriptionLifecycle(t *testing.T) {
	db, url := testStoreWithURL(t, 5)
	hub := testwakeups.NewHub(t, url, store.MailboxNotifyChannel)
	peers := authorityClients(t, db, &authorityInventory{}, hub)
	ctx := authoritySVIDContext(t)
	for _, id := range []string{"first", "second"} {
		if _, err := createSessionForCaller(db, ctx, id, environmentUID, &sessionpb.SessionSpec{}, nil, peers.owner, testStoreCaller()); err != nil {
			t.Fatal(err)
		}
	}
	client := peers.sameNamedIdentity
	req := &notificationspb.CreateSubscriptionRequest{
		SessionId: "first", IdempotencyKey: "key",
		Source: &notificationspb.Source{Provider: &notificationspb.Source_Actions{
			Actions: &notificationspb.ActionsSource{RequestId: uuid.NewString()},
		}},
	}
	if _, err := peers.otherIdentity.CreateSubscription(ctx, req); status.Code(err) != codes.NotFound {
		t.Fatalf("stranger create: %v", err)
	}
	if _, err := peers.component.CreateSubscription(ctx, req); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("component create: %v", err)
	}
	subResponse, err := client.CreateSubscription(ctx, req)
	sub := subResponse.GetSubscription()
	if err != nil || sub.Accepted != nil || sub.Version <= 0 {
		t.Fatalf("pending: %v %v", sub, err)
	}
	ref := &dispatcherpb.SubscriptionRef{SessionId: req.SessionId, SubscriptionId: sub.SubscriptionId}
	get := &dispatcherpb.GetSubscriptionRequest{SessionId: req.SessionId, SubscriptionId: sub.SubscriptionId}
	cancel := &dispatcherpb.CancelSubscriptionRequest{SessionId: req.SessionId, SubscriptionId: sub.SubscriptionId}
	if got, err := client.GetSubscription(ctx, get); err != nil || !proto.Equal(got.GetSubscription(), sub) {
		t.Fatalf("get: %v %v", got, err)
	}
	if _, err := peers.otherIdentity.GetSubscription(ctx, get); status.Code(err) != codes.NotFound {
		t.Fatalf("stranger get: %v", err)
	}
	if _, err := peers.otherIdentity.CancelSubscription(ctx, cancel); status.Code(err) != codes.NotFound {
		t.Fatalf("stranger cancel: %v", err)
	}
	retry := proto.CloneOf(req)
	retry.LifetimeDays = new(int32(7))
	if got, err := client.CreateSubscription(ctx, retry); err != nil || !proto.Equal(sub, got.GetSubscription()) {
		t.Fatalf("retry: %v %v", got, err)
	}
	retry.LifetimeDays = new(int32(8))
	if _, err := client.CreateSubscription(ctx, retry); status.Code(err) != codes.AlreadyExists {
		t.Fatalf("conflict: %v", err)
	}
	retry.IdempotencyKey = "other"
	for _, session := range []string{"first", "second"} {
		retry.SessionId = session
		if _, err := client.CreateSubscription(ctx, retry); status.Code(err) != codes.ResourceExhausted {
			t.Fatalf("quota %s: %v", session, err)
		}
	}
	list := &dispatcherpb.ListSubscriptionsRequest{SessionId: req.SessionId}
	watch := &dispatcherpb.WatchSubscriptionsRequest{SessionId: req.SessionId}
	page, err := client.ListSubscriptions(ctx, list)
	if err != nil || len(page.Subscriptions) != 1 || !proto.Equal(page.Subscriptions[0], sub) {
		t.Fatalf("list: %v %v", page, err)
	}
	// The app reads as a Dispatcher service, without the owner's creation key.
	unkeyed := proto.CloneOf(sub)
	unkeyed.IdempotencyKey = ""
	if page, err := peers.component.ListSubscriptions(ctx, list); err != nil || len(page.Subscriptions) != 1 || !proto.Equal(page.Subscriptions[0], unkeyed) {
		t.Fatalf("app list: %v %v", page, err)
	}
	appCtx, stopApp := context.WithCancel(ctx)
	appWatch, err := peers.component.WatchSubscriptions(appCtx, watch)
	if err != nil {
		t.Fatal(err)
	}
	if f, err := appWatch.Recv(); err != nil || !proto.Equal(f.GetUpsert(), unkeyed) {
		t.Fatalf("app watch upsert: %v %v", f, err)
	}
	if f, err := appWatch.Recv(); err != nil || f.GetCaughtUp() == nil {
		t.Fatalf("app watch caught up: %v %v", f, err)
	}
	stopApp()
	if _, err := peers.otherIdentity.ListSubscriptions(ctx, list); status.Code(err) != codes.NotFound {
		t.Fatalf("stranger list: %v", err)
	}
	strangerWatch, err := peers.otherIdentity.WatchSubscriptions(ctx, watch)
	if err != nil {
		t.Fatal(err)
	}
	if f, err := strangerWatch.Recv(); status.Code(err) != codes.NotFound {
		t.Fatalf("stranger watch: %v %v", f, err)
	}
	for name, ownerOnly := range map[string]func() error{
		"get":    func() error { _, err := peers.component.GetSubscription(ctx, get); return err },
		"cancel": func() error { _, err := peers.component.CancelSubscription(ctx, cancel); return err },
		"renew": func() error {
			_, err := peers.component.RenewSubscription(ctx, &dispatcherpb.RenewSubscriptionRequest{Subscription: ref, Version: sub.Version})
			return err
		},
	} {
		if err := ownerOnly(); status.Code(err) != codes.PermissionDenied {
			t.Fatalf("app %s: %v", name, err)
		}
	}
	watch.AfterVersion = sub.Version
	stream, err := client.WatchSubscriptions(ctx, watch)
	if err != nil {
		t.Fatal(err)
	}
	if f, err := stream.Recv(); err != nil || f.GetCaughtUp() == nil {
		t.Fatalf("resume: %v %v", f, err)
	}
	id := uuid.MustParse(sub.SubscriptionId)
	if _, err := db.DecideSubscription(ctx, id, store.SubscriptionDecision{Accepted: true}, store.ServiceCaller{SPIFFEID: peertls.ActionsURI}); err != nil {
		t.Fatal(err)
	}
	frame, err := stream.Recv()
	active := frame.GetUpsert()
	if err != nil || !active.GetAccepted() || active.GetDecisionCursor() != 1 || active.Version <= sub.Version {
		t.Fatalf("decision: %v %v", frame, err)
	}
	checkReport := func(want *notificationspb.Subscription) {
		t.Helper()
		got, err := client.GetSubscription(ctx, get)
		if err != nil || !proto.Equal(got.GetSubscription(), active) || !proto.Equal(got.GetProviderStatus(), want) {
			t.Fatalf("active watch with report %v: %v %v", want, got, err)
		}
	}
	checkReport(nil)
	report := func(view *notificationspb.Subscription) {
		t.Helper()
		data, err := proto.Marshal(view)
		if err != nil {
			t.Fatal(err)
		}
		if err := db.ReportProviderStatus(ctx, id, store.ServiceCaller{SPIFFEID: peertls.ActionsURI}, data); err != nil {
			t.Fatal(err)
		}
		checkReport(view)
	}
	now := timestamppb.Now()
	report(&notificationspb.Subscription{
		Id: sub.SubscriptionId, LastSuccessAt: timestamppb.New(now.AsTime().Add(-time.Minute)),
		ErrorKind: notificationspb.SourceFailureKind_SOURCE_FAILURE_KIND_UNAVAILABLE.Enum(),
		Error:     proto.String("unavailable"), ErrorSince: now, ErrorObservedAt: now,
	})
	if _, err := peers.otherIdentity.GetSubscription(ctx, get); status.Code(err) != codes.NotFound {
		t.Fatalf("stranger reading diagnostics: %v", err)
	}
	report(&notificationspb.Subscription{Id: sub.SubscriptionId, LastSuccessAt: timestamppb.Now()})
	renewal := &dispatcherpb.RenewSubscriptionRequest{Subscription: ref, Version: sub.Version, LifetimeDays: new(int32(14))}
	if _, err := client.RenewSubscription(ctx, renewal); status.Code(err) != codes.Aborted {
		t.Fatalf("stale renewal: %v", err)
	}
	renewal.Version = active.Version
	renewedResponse, err := client.RenewSubscription(ctx, renewal)
	renewed := renewedResponse.GetSubscription()
	if err != nil || !renewed.ExpiresAt.AsTime().After(active.ExpiresAt.AsTime()) {
		t.Fatalf("renew: %v %v", renewed, err)
	}
	if f, err := stream.Recv(); err != nil || !proto.Equal(f.GetUpsert(), renewed) {
		t.Fatalf("renewal frame: %v %v", f, err)
	}
	cancelledResponse, err := client.CancelSubscription(ctx, cancel)
	cancelled := cancelledResponse.GetSubscription()
	if got, err := client.GetSubscription(ctx, get); err != nil || !proto.Equal(got.GetSubscription(), cancelled) || got.GetProviderStatus() != nil {
		t.Fatalf("cancelled watch: %v %v", got, err)
	}
	if err != nil || !cancelled.Cancelled {
		t.Fatalf("cancel: %v %v", cancelled, err)
	}
	if f, err := stream.Recv(); err != nil || !proto.Equal(f.GetUpsert(), cancelled) {
		t.Fatalf("cancel frame: %v %v", f, err)
	}
	if again, err := client.CancelSubscription(ctx, cancel); err != nil || !proto.Equal(again.GetSubscription(), cancelled) {
		t.Fatalf("repeat cancel: %v %v", again, err)
	}
	if got, err := client.CreateSubscription(ctx, req); err != nil || !proto.Equal(got.GetSubscription(), cancelled) {
		t.Fatalf("cancelled retry: %v %v", got, err)
	}
	if _, err := client.CreateSubscription(ctx, retry); err != nil {
		t.Fatalf("quota not released: %v", err)
	}
}

func TestGitHubSubscriptionCreationKey(t *testing.T) {
	db, _ := testStoreWithURL(t, 5)
	peers := authorityClients(t, db, &authorityInventory{}, nil)
	ctx := authoritySVIDContext(t)
	if _, err := createSessionForCaller(db, ctx, "github", environmentUID, &sessionpb.SessionSpec{}, nil, peers.owner, testStoreCaller()); err != nil {
		t.Fatal(err)
	}
	client := peers.sameNamedIdentity
	gh := &notificationspb.GitHubSource{
		Repository: "owner/repo",
		Subject: &notificationspb.GitHubSubject{Subject: &notificationspb.GitHubSubject_PullRequest{
			PullRequest: &notificationspb.PullRequestSubject{Number: 42},
		}},
	}
	req := &notificationspb.CreateSubscriptionRequest{
		SessionId: "github", IdempotencyKey: "key",
		Source: &notificationspb.Source{Provider: &notificationspb.Source_Github{Github: gh}},
	}
	gh.Events = []*notificationspb.GitHubEventFilter{{Event: notificationspb.GitHubEventName_GITHUB_EVENT_NAME_PUSH}}
	if _, err := client.CreateSubscription(ctx, req); status.Code(err) != codes.InvalidArgument {
		t.Fatalf("push on PR: %v", err)
	}
	filter := &notificationspb.GitHubEventFilter{
		Event:   notificationspb.GitHubEventName_GITHUB_EVENT_NAME_ISSUE_COMMENT,
		Actions: []string{"edited", "created", "created"},
	}
	gh.Events = []*notificationspb.GitHubEventFilter{filter, filter}
	subResponse, err := client.CreateSubscription(ctx, req)
	sub := subResponse.GetSubscription()
	if err != nil {
		t.Fatal(err)
	}
	filter.Actions = []string{"created", "edited"}
	gh.Events = []*notificationspb.GitHubEventFilter{filter}
	if got, err := client.CreateSubscription(ctx, req); err != nil || !proto.Equal(got.GetSubscription(), sub) {
		t.Fatalf("equivalent filters: %v %v", got, err)
	}
	gh.Subject.GetPullRequest().Number++
	if _, err := client.CreateSubscription(ctx, req); status.Code(err) != codes.AlreadyExists {
		t.Fatalf("different subject: %v", err)
	}
}

func TestSubscriptionReadsUnavailableWhileDisabled(t *testing.T) {
	db, _ := testStoreWithURL(t, 5)
	service := &Service{IdentityNames: identityNames(testExecutionIdentity()), Store: db, DispatcherServices: sets.New(peertls.AppURI)}
	rule, err := auth.Services([]string{peertls.AppURI})
	if err != nil {
		t.Fatal(err)
	}
	conn := grpcmethods.ServeTLSWithTimeout(t, 0, peertls.SessionDispatcherURI, Methods(rule), func(server *grpc.Server) {
		dispatcherpb.RegisterSessionDispatcherServiceServer(server, service)
	}, peertls.AppURI)
	app := dispatcherpb.NewSessionDispatcherServiceClient(grpcmethods.AsCaller(conn, peertls.AppURI))
	list := &dispatcherpb.ListSubscriptionsRequest{SessionId: "test-legacy-session"}
	if _, err := app.ListSubscriptions(t.Context(), list); status.Code(err) != codes.Unavailable {
		t.Fatalf("list: %v", err)
	}
	stream, err := app.WatchSubscriptions(t.Context(), &dispatcherpb.WatchSubscriptionsRequest{SessionId: list.SessionId})
	if err != nil {
		t.Fatal(err)
	}
	if f, err := stream.Recv(); status.Code(err) != codes.Unavailable {
		t.Fatalf("watch: %v %v", f, err)
	}
}
