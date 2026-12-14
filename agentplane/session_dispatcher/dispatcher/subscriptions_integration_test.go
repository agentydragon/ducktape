package dispatcher

import (
	"testing"

	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	"github.com/agentydragon/ducktape/agentplane/notification_service/api/notifications/notificationspb"
	sessionpb "github.com/agentydragon/ducktape/agentplane/proto/session"
	dispatcherpb "github.com/agentydragon/ducktape/agentplane/session_dispatcher/dispatcher/api/session/session_dispatcherpb"
	"github.com/agentydragon/ducktape/agentplane/session_dispatcher/internal/store"
	testwakeups "github.com/agentydragon/ducktape/agentplane/testing/wakeups"
	"github.com/google/uuid"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
)

func TestSubscriptionLifecycle(t *testing.T) {
	db, url := testStoreWithURL(t, 5)
	hub := testwakeups.NewHub(t, url, store.MailboxNotifyChannel)
	peers := authorityClients(t, db, &authorityInventory{}, hub)
	ctx := authoritySVIDContext(t)
	for _, id := range []string{"first", "second"} {
		if _, err := createSessionForCaller(db, ctx, id, "sandbox", sandboxUID, &sessionpb.SessionSpec{}, nil, peers.owner, testStoreCaller()); err != nil {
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
	sub, err := client.CreateSubscription(ctx, req)
	if err != nil || sub.Accepted != nil || sub.Version <= 0 {
		t.Fatalf("pending: %v %v", sub, err)
	}
	ref := &dispatcherpb.SubscriptionRef{SessionId: req.SessionId, SubscriptionId: sub.SubscriptionId}
	if got, err := client.GetSubscription(ctx, ref); err != nil || !proto.Equal(got, sub) {
		t.Fatalf("get: %v %v", got, err)
	}
	if _, err := peers.otherIdentity.GetSubscription(ctx, ref); status.Code(err) != codes.NotFound {
		t.Fatalf("stranger get: %v", err)
	}
	if _, err := peers.otherIdentity.CancelSubscription(ctx, ref); status.Code(err) != codes.NotFound {
		t.Fatalf("stranger cancel: %v", err)
	}
	retry := proto.CloneOf(req)
	retry.LifetimeDays = new(int32(7))
	if got, err := client.CreateSubscription(ctx, retry); err != nil || !proto.Equal(sub, got) {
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
	page, err := client.ListSubscriptions(ctx, list)
	if err != nil || len(page.Subscriptions) != 1 || !proto.Equal(page.Subscriptions[0], sub) {
		t.Fatalf("list: %v %v", page, err)
	}
	list.AfterVersion = sub.Version
	stream, err := client.WatchSubscriptions(ctx, list)
	if err != nil {
		t.Fatal(err)
	}
	if f, err := stream.Recv(); err != nil || f.GetCaughtUp() == nil {
		t.Fatalf("resume: %v %v", f, err)
	}
	id := uuid.MustParse(sub.SubscriptionId)
	if _, err := db.DecideSubscription(ctx, id, store.SubscriptionDecision{Accepted: true}, store.ServiceCaller{SPIFFEID: peertls.NotificationsURI}); err != nil {
		t.Fatal(err)
	}
	frame, err := stream.Recv()
	active := frame.GetUpsert()
	if err != nil || !active.GetAccepted() || active.GetDecisionCursor() != 1 || active.Version <= sub.Version {
		t.Fatalf("decision: %v %v", frame, err)
	}
	renewal := &dispatcherpb.RenewSubscriptionRequest{Subscription: ref, Version: sub.Version, LifetimeDays: new(int32(14))}
	if _, err := client.RenewSubscription(ctx, renewal); status.Code(err) != codes.Aborted {
		t.Fatalf("stale renewal: %v", err)
	}
	renewal.Version = active.Version
	renewed, err := client.RenewSubscription(ctx, renewal)
	if err != nil || !renewed.ExpiresAt.AsTime().After(active.ExpiresAt.AsTime()) {
		t.Fatalf("renew: %v %v", renewed, err)
	}
	if f, err := stream.Recv(); err != nil || !proto.Equal(f.GetUpsert(), renewed) {
		t.Fatalf("renewal frame: %v %v", f, err)
	}
	cancelled, err := client.CancelSubscription(ctx, ref)
	if err != nil || !cancelled.Cancelled {
		t.Fatalf("cancel: %v %v", cancelled, err)
	}
	if f, err := stream.Recv(); err != nil || !proto.Equal(f.GetUpsert(), cancelled) {
		t.Fatalf("cancel frame: %v %v", f, err)
	}
	if again, err := client.CancelSubscription(ctx, ref); err != nil || !proto.Equal(again, cancelled) {
		t.Fatalf("repeat cancel: %v %v", again, err)
	}
	if got, err := client.CreateSubscription(ctx, req); err != nil || !proto.Equal(got, cancelled) {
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
	if _, err := createSessionForCaller(db, ctx, "github", "sandbox", sandboxUID, &sessionpb.SessionSpec{}, nil, peers.owner, testStoreCaller()); err != nil {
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
	sub, err := client.CreateSubscription(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	filter.Actions = []string{"created", "edited"}
	gh.Events = []*notificationspb.GitHubEventFilter{filter}
	if got, err := client.CreateSubscription(ctx, req); err != nil || !proto.Equal(got, sub) {
		t.Fatalf("equivalent filters: %v %v", got, err)
	}
	gh.Subject.GetPullRequest().Number++
	if _, err := client.CreateSubscription(ctx, req); status.Code(err) != codes.AlreadyExists {
		t.Fatalf("different subject: %v", err)
	}
}
