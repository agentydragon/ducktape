package cli

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	dispatcherpb "github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/api/session_dispatcherpb"
	"github.com/agentydragon/ducktape/agentplane/subscriptions/api/notificationspb"
	"github.com/agentydragon/ducktape/agentplane/testing/grpcserver"
	"google.golang.org/genproto/googleapis/rpc/errdetails"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/durationpb"
	"google.golang.org/protobuf/types/known/timestamppb"
)

const subscriptionID = "00000000-0000-0000-0000-0000000000b1"

func TestNotificationsGuideIsAvailableWithoutServiceConfiguration(t *testing.T) {
	code, stdout, stderr := invoke(guideEnv(t), "guide", "/notifications/inbox_handling.md")
	if code != 0 || !strings.Contains(stdout, "/notifications/inbox_handling.md") {
		t.Fatalf("guide: exit %d, stdout %q, stderr %q", code, stdout, stderr)
	}
}

func TestSubscribeCreateAcceptsActionSourceAsProtoJSON(t *testing.T) {
	server := &notificationsServer{subscription: pullRequestSubscription(1, false)}
	cli := newCLI(notificationsEnv(serveNotifications(t, server)), `{"sessionId":"session-1","idempotencyKey":"follow-1","source":{"actions":{"requestId":"action-1","afterSequence":7}}}`)
	if code := cli.run("notifications", "subscribe", "create", "--request-file", "-"); code != 0 {
		t.Fatalf("create: exit %d: %s", code, cli.stderr.String())
	}
	requests := received[*notificationspb.CreateSubscriptionRequest](&server.unaryLog)
	if len(requests) != 1 || requests[0].GetSessionId() != "session-1" || requests[0].GetIdempotencyKey() != "follow-1" || requests[0].GetSource().GetActions().GetRequestId() != "action-1" || requests[0].GetSource().GetActions().GetAfterSequence() != 7 {
		t.Fatalf("create requests: %v", requests)
	}
}

type notificationsServer struct {
	dispatcherpb.UnimplementedSessionDispatcherServiceServer

	subscription *dispatcherpb.MailboxSubscription
	err          error
	renewed      *dispatcherpb.MailboxSubscription
	renewErr     error
	list         func(*dispatcherpb.ListSubscriptionsRequest) []*dispatcherpb.MailboxSubscription

	unaryLog
}

func (s *notificationsServer) CreateSubscription(_ context.Context, request *notificationspb.CreateSubscriptionRequest) (*dispatcherpb.CreateSubscriptionResponse, error) {
	return &dispatcherpb.CreateSubscriptionResponse{Subscription: s.subscription}, s.err
}

func (s *notificationsServer) ListSubscriptions(_ context.Context, request *dispatcherpb.ListSubscriptionsRequest) (*dispatcherpb.ListSubscriptionsResponse, error) {
	if s.list != nil {
		return &dispatcherpb.ListSubscriptionsResponse{Subscriptions: s.list(request)}, nil
	}
	return &dispatcherpb.ListSubscriptionsResponse{Subscriptions: []*dispatcherpb.MailboxSubscription{s.subscription}}, s.err
}

func (s *notificationsServer) GetSubscription(_ context.Context, request *dispatcherpb.GetSubscriptionRequest) (*dispatcherpb.GetSubscriptionResponse, error) {
	return &dispatcherpb.GetSubscriptionResponse{Subscription: s.subscription}, s.err
}

func (s *notificationsServer) RenewSubscription(_ context.Context, request *dispatcherpb.RenewSubscriptionRequest) (*dispatcherpb.RenewSubscriptionResponse, error) {
	return &dispatcherpb.RenewSubscriptionResponse{Subscription: s.renewed}, s.renewErr
}

func (s *notificationsServer) CancelSubscription(_ context.Context, request *dispatcherpb.CancelSubscriptionRequest) (*dispatcherpb.CancelSubscriptionResponse, error) {
	return &dispatcherpb.CancelSubscriptionResponse{Subscription: s.subscription}, s.err
}

func serveNotifications(t *testing.T, servicer *notificationsServer) string {
	t.Helper()
	server := servicer.newServer()
	dispatcherpb.RegisterSessionDispatcherServiceServer(server, servicer)
	address := grpcserver.Serve(t, server)
	return "http://" + address
}

func pullRequestSubscription(version int64, cancelled bool) *dispatcherpb.MailboxSubscription {
	return &dispatcherpb.MailboxSubscription{
		SubscriptionId: subscriptionID, SessionId: "00000000-0000-4000-8000-0000000000b2", IdempotencyKey: "k", Version: version,
		Cancelled: cancelled, ExpiresAt: timestamppb.New(time.Date(2026, 1, 8, 0, 0, 0, 0, time.UTC)),
		Source: &notificationspb.Source{Provider: &notificationspb.Source_Github{Github: &notificationspb.GitHubSource{
			Repository: "owner/repo",
			Subject: &notificationspb.GitHubSubject{Subject: &notificationspb.GitHubSubject_PullRequest{
				PullRequest: &notificationspb.PullRequestSubject{Number: 7},
			}},
		}}},
	}
}

func subscribeArgs(extra ...string) []string {
	return append([]string{"notifications", "subscribe", "github", "pr", "owner/repo#7"}, extra...)
}

func subscribeGitHubSource(t *testing.T, args ...string) *notificationspb.GitHubSource {
	t.Helper()
	commandArgs := append([]string{"notifications", "subscribe", "github"}, args...)
	servicer := &notificationsServer{subscription: pullRequestSubscription(1, false)}
	code, stdout, stderr := invoke(notificationsEnv(serveNotifications(t, servicer)), commandArgs...)
	requests := received[*notificationspb.CreateSubscriptionRequest](&servicer.unaryLog)
	if code != 0 || len(requests) != 1 {
		t.Fatalf("exit %d, %d creations, stdout %q, stderr %q", code, len(requests), stdout, stderr)
	}
	return requests[0].GetSource().GetGithub()
}

func testGitHubEvent(event notificationspb.GitHubEventName) *notificationspb.GitHubEventFilter {
	return &notificationspb.GitHubEventFilter{Event: event}
}

func testCheckEvents() []*notificationspb.GitHubEventFilter {
	return []*notificationspb.GitHubEventFilter{
		testGitHubEvent(notificationspb.GitHubEventName_GITHUB_EVENT_NAME_CHECK_RUN),
		testGitHubEvent(notificationspb.GitHubEventName_GITHUB_EVENT_NAME_STATUS),
	}
}

func testBranchHeadEvents() []*notificationspb.GitHubEventFilter {
	return []*notificationspb.GitHubEventFilter{
		testGitHubEvent(notificationspb.GitHubEventName_GITHUB_EVENT_NAME_PUSH),
		testGitHubEvent(notificationspb.GitHubEventName_GITHUB_EVENT_NAME_CREATE),
		testGitHubEvent(notificationspb.GitHubEventName_GITHUB_EVENT_NAME_DELETE),
	}
}

func TestSubscribeToAPullRequest(t *testing.T) {
	servicer := &notificationsServer{subscription: pullRequestSubscription(1, false)}
	code, stdout, stderr := invoke(notificationsEnv(serveNotifications(t, servicer)), append(subscribeArgs(), "--json")...)
	sent := received[*notificationspb.CreateSubscriptionRequest](&servicer.unaryLog)
	if code != 0 || len(sent) != 1 || decodeObject(t, stdout)["id"] != subscriptionID {
		t.Fatalf("exit %d, %d creations, stdout %q, stderr %q", code, len(sent), stdout, stderr)
	}
	got := sent[0]
	if got.GetSessionId() != "test-session" {
		t.Errorf("Session = %q, want the environment's", got.GetSessionId())
	}
	github := got.GetSource().GetGithub()
	if github.GetRepository() != "owner/repo" || github.GetSubject().GetPullRequest().GetNumber() != 7 {
		t.Errorf("source = %v", got.GetSource())
	}
	if len(github.GetEvents()) != 0 || got.LifetimeDays != nil || got.GetIdempotencyKey() == "" {
		t.Errorf("events %v, lifetime %v, key %q; want default events and lifetime and a derived key", github.GetEvents(), got.LifetimeDays, got.GetIdempotencyKey())
	}
	if !slices.Equal(servicer.authorization(), []string{"Bearer " + testCredential}) {
		t.Errorf("authorization = %v, want the configured placeholder as a bearer", servicer.authorization())
	}
}

func TestPullRequestInterestFlagsComposeAndIncludeRepairableChecks(t *testing.T) {
	source := subscribeGitHubSource(t, "pr", "owner/repo#7", "--feedback", "--conflicts", "--lifecycle", "--checks", "--event", "GITHUB_EVENT_NAME_WORKFLOW_JOB:completed")
	want := &notificationspb.GitHubSource{
		Repository: "owner/repo",
		Subject: &notificationspb.GitHubSubject{Subject: &notificationspb.GitHubSubject_PullRequest{
			PullRequest: &notificationspb.PullRequestSubject{Number: 7},
		}},
		Events: []*notificationspb.GitHubEventFilter{
			testGitHubEvent(notificationspb.GitHubEventName_GITHUB_EVENT_NAME_PULL_REQUEST),
			testGitHubEvent(notificationspb.GitHubEventName_GITHUB_EVENT_NAME_ISSUE_COMMENT),
			testGitHubEvent(notificationspb.GitHubEventName_GITHUB_EVENT_NAME_PULL_REQUEST_REVIEW),
			testGitHubEvent(notificationspb.GitHubEventName_GITHUB_EVENT_NAME_PULL_REQUEST_REVIEW_COMMENT),
			testGitHubEvent(notificationspb.GitHubEventName_GITHUB_EVENT_NAME_CHECK_RUN),
			testGitHubEvent(notificationspb.GitHubEventName_GITHUB_EVENT_NAME_STATUS),
			{Event: notificationspb.GitHubEventName_GITHUB_EVENT_NAME_WORKFLOW_JOB, Actions: []string{"completed"}},
			testGitHubEvent(notificationspb.GitHubEventName_GITHUB_EVENT_NAME_MERGEABILITY_CHANGED),
		},
	}
	if !proto.Equal(source, want) {
		t.Errorf("source = %v, want %v", source, want)
	}
}

func TestPullRequestEventFlagAloneStillReplacesDefaults(t *testing.T) {
	source := subscribeGitHubSource(t, "pr", "owner/repo#7", "--event", "GITHUB_EVENT_NAME_ISSUE_COMMENT:created")
	want := &notificationspb.GitHubSource{
		Repository: "owner/repo",
		Subject: &notificationspb.GitHubSubject{Subject: &notificationspb.GitHubSubject_PullRequest{
			PullRequest: &notificationspb.PullRequestSubject{Number: 7},
		}},
		Events: []*notificationspb.GitHubEventFilter{{
			Event:   notificationspb.GitHubEventName_GITHUB_EVENT_NAME_ISSUE_COMMENT,
			Actions: []string{"created"},
		}},
	}
	if !proto.Equal(source, want) {
		t.Errorf("source = %v, want %v", source, want)
	}
}

func TestBranchSubscribeDefaultsToExplicitRefEventsAndComposesChecks(t *testing.T) {
	bare := subscribeGitHubSource(t, "branch", "owner/repo", "feature/x")
	bareWant := &notificationspb.GitHubSource{
		Repository: "owner/repo",
		Subject: &notificationspb.GitHubSubject{Subject: &notificationspb.GitHubSubject_Branch{
			Branch: &notificationspb.BranchSubject{Name: "feature/x"},
		}},
		Events: testBranchHeadEvents(),
	}
	if !proto.Equal(bare, bareWant) {
		t.Errorf("bare branch source = %v, want %v", bare, bareWant)
	}
	headOnly := subscribeGitHubSource(t, "branch", "owner/repo", "feature/x", "--head")
	if !proto.Equal(headOnly, bareWant) {
		t.Errorf("branch --head source = %v, want %v", headOnly, bareWant)
	}
	checksOnly := subscribeGitHubSource(t, "branch", "owner/repo", "feature/x", "--checks")
	checksWant := proto.Clone(bareWant).(*notificationspb.GitHubSource)
	checksWant.Events = testCheckEvents()
	if !proto.Equal(checksOnly, checksWant) {
		t.Errorf("branch --checks source = %v, want %v", checksOnly, checksWant)
	}
	combined := subscribeGitHubSource(t, "branch", "owner/repo", "feature/x", "--head", "--checks")
	combinedWant := proto.Clone(bareWant).(*notificationspb.GitHubSource)
	combinedWant.Events = []*notificationspb.GitHubEventFilter{
		testGitHubEvent(notificationspb.GitHubEventName_GITHUB_EVENT_NAME_CHECK_RUN),
		testGitHubEvent(notificationspb.GitHubEventName_GITHUB_EVENT_NAME_STATUS),
		testGitHubEvent(notificationspb.GitHubEventName_GITHUB_EVENT_NAME_PUSH),
		testGitHubEvent(notificationspb.GitHubEventName_GITHUB_EVENT_NAME_CREATE),
		testGitHubEvent(notificationspb.GitHubEventName_GITHUB_EVENT_NAME_DELETE),
	}
	if !proto.Equal(combined, combinedWant) {
		t.Errorf("branch --head --checks source = %v, want %v", combined, combinedWant)
	}
	custom := subscribeGitHubSource(t, "branch", "owner/repo", "feature/x", "--checks", "--event", "GITHUB_EVENT_NAME_WORKFLOW_JOB:completed")
	customWant := &notificationspb.GitHubSource{
		Repository: "owner/repo",
		Subject: &notificationspb.GitHubSubject{Subject: &notificationspb.GitHubSubject_Branch{
			Branch: &notificationspb.BranchSubject{Name: "feature/x"},
		}},
		Events: []*notificationspb.GitHubEventFilter{
			testGitHubEvent(notificationspb.GitHubEventName_GITHUB_EVENT_NAME_CHECK_RUN),
			testGitHubEvent(notificationspb.GitHubEventName_GITHUB_EVENT_NAME_STATUS),
			{Event: notificationspb.GitHubEventName_GITHUB_EVENT_NAME_WORKFLOW_JOB, Actions: []string{"completed"}},
		},
	}
	if !proto.Equal(custom, customWant) {
		t.Errorf("branch --checks --event source = %v, want %v", custom, customWant)
	}
	customOnly := subscribeGitHubSource(t, "branch", "owner/repo", "feature/x", "--event", "GITHUB_EVENT_NAME_PUSH")
	customOnlyWant := proto.Clone(bareWant).(*notificationspb.GitHubSource)
	customOnlyWant.Events = []*notificationspb.GitHubEventFilter{testGitHubEvent(notificationspb.GitHubEventName_GITHUB_EVENT_NAME_PUSH)}
	if !proto.Equal(customOnly, customOnlyWant) {
		t.Errorf("branch --event source = %v, want %v", customOnly, customOnlyWant)
	}
}

func TestCommitSubscribeRetainsDefaultsOrSelectsAllChecks(t *testing.T) {
	sha := strings.Repeat("a", 40)
	bare := subscribeGitHubSource(t, "commit", "owner/repo", sha)
	if bare.GetEvents() != nil || bare.GetSubject().GetCommit().GetSha() != sha {
		t.Errorf("bare commit source = %v, want server defaults for %s", bare, sha)
	}
	withChecks := subscribeGitHubSource(t, "commit", "owner/repo", sha, "--checks")
	want := &notificationspb.GitHubSource{
		Repository: "owner/repo",
		Subject: &notificationspb.GitHubSubject{Subject: &notificationspb.GitHubSubject_Commit{
			Commit: &notificationspb.CommitSubject{Sha: sha},
		}},
		Events: testCheckEvents(),
	}
	if !proto.Equal(withChecks, want) {
		t.Errorf("commit --checks source = %v, want %v", withChecks, want)
	}
	custom := subscribeGitHubSource(t, "commit", "owner/repo", sha, "--event", "GITHUB_EVENT_NAME_WORKFLOW_RUN:completed")
	customWant := &notificationspb.GitHubSource{
		Repository: "owner/repo",
		Subject: &notificationspb.GitHubSubject{Subject: &notificationspb.GitHubSubject_Commit{
			Commit: &notificationspb.CommitSubject{Sha: sha},
		}},
		Events: []*notificationspb.GitHubEventFilter{{
			Event:   notificationspb.GitHubEventName_GITHUB_EVENT_NAME_WORKFLOW_RUN,
			Actions: []string{"completed"},
		}},
	}
	if !proto.Equal(custom, customWant) {
		t.Errorf("commit --event source = %v, want %v", custom, customWant)
	}
	combined := subscribeGitHubSource(t, "commit", "owner/repo", sha, "--checks", "--event", "GITHUB_EVENT_NAME_WORKFLOW_RUN:completed")
	combinedWant := proto.Clone(want).(*notificationspb.GitHubSource)
	combinedWant.Events = []*notificationspb.GitHubEventFilter{
		testGitHubEvent(notificationspb.GitHubEventName_GITHUB_EVENT_NAME_CHECK_RUN),
		testGitHubEvent(notificationspb.GitHubEventName_GITHUB_EVENT_NAME_STATUS),
		{Event: notificationspb.GitHubEventName_GITHUB_EVENT_NAME_WORKFLOW_RUN, Actions: []string{"completed"}},
	}
	if !proto.Equal(combined, combinedWant) {
		t.Errorf("commit --checks --event source = %v, want %v", combined, combinedWant)
	}
}

func TestCommitSubscribeRejectsNonCanonicalSHAWithoutCallingService(t *testing.T) {
	servicer := &notificationsServer{subscription: pullRequestSubscription(1, false)}
	code, _, _ := invoke(notificationsEnv(serveNotifications(t, servicer)), "notifications", "subscribe", "github", "commit", "owner/repo", strings.Repeat("A", 40))
	if code != 2 || len(received[*notificationspb.CreateSubscriptionRequest](&servicer.unaryLog)) != 0 {
		t.Errorf("exit %d and requests %v, want usage exit 2 without a request", code, received[*notificationspb.CreateSubscriptionRequest](&servicer.unaryLog))
	}
}

func TestSubscribeDerivesItsKeyFromTheSource(t *testing.T) {
	servicer := &notificationsServer{subscription: pullRequestSubscription(1, false)}
	env := notificationsEnv(serveNotifications(t, servicer))
	for _, args := range [][]string{
		subscribeArgs(),
		subscribeArgs("--lifetime-days", "30"),
		subscribeArgs("--event", "GITHUB_EVENT_NAME_ISSUE_COMMENT:created", "--event", "GITHUB_EVENT_NAME_CHECK_RUN:requested,completed"),
		subscribeArgs("--event", "GITHUB_EVENT_NAME_CHECK_RUN:completed,requested", "--event", "GITHUB_EVENT_NAME_ISSUE_COMMENT:created"),
		{"notifications", "subscribe", "github", "pr", "owner/repo#8"},
		subscribeArgs("--key", "explicit"),
	} {
		invoke(env, args...)
	}
	var keys []string
	for _, sent := range received[*notificationspb.CreateSubscriptionRequest](&servicer.unaryLog) {
		keys = append(keys, sent.GetIdempotencyKey())
	}
	if len(keys) != 6 {
		t.Fatalf("keys = %v, want 6", keys)
	}
	same := func(i, j int) bool { return keys[i] == keys[j] }
	if !same(0, 1) || !same(2, 3) || same(0, 2) || same(0, 4) || keys[5] != "explicit" {
		t.Errorf("keys = %v; want one per source: lifetime and event order do not matter, events and number do", keys)
	}
}

func TestSubscribeEventsReplaceTheDefaults(t *testing.T) {
	servicer := &notificationsServer{subscription: pullRequestSubscription(1, false)}
	invoke(notificationsEnv(serveNotifications(t, servicer)), subscribeArgs(
		"--event", "GITHUB_EVENT_NAME_PULL_REQUEST_REVIEW", "--event", "GITHUB_EVENT_NAME_CHECK_RUN:completed,requested", "--event", "GITHUB_EVENT_NAME_PULL_REQUEST_REVIEW", "--lifetime-days", "14",
	)...)
	sent := received[*notificationspb.CreateSubscriptionRequest](&servicer.unaryLog)
	if len(sent) != 1 {
		t.Fatalf("%d creations, want 1", len(sent))
	}
	want := []*notificationspb.GitHubEventFilter{
		{Event: notificationspb.GitHubEventName_GITHUB_EVENT_NAME_PULL_REQUEST_REVIEW},
		{Event: notificationspb.GitHubEventName_GITHUB_EVENT_NAME_CHECK_RUN, Actions: []string{"completed", "requested"}},
	}
	events := sent[0].GetSource().GetGithub().GetEvents()
	if len(events) != len(want) || !proto.Equal(events[0], want[0]) || !proto.Equal(events[1], want[1]) || sent[0].GetLifetimeDays() != 14 {
		t.Errorf("events %v, lifetime %v; want %v and 14", events, sent[0].LifetimeDays, want)
	}
}

func TestSubscribeOnlyToMergeabilityReplacesTheDefaultEvents(t *testing.T) {
	servicer := &notificationsServer{subscription: pullRequestSubscription(1, false)}
	invoke(notificationsEnv(serveNotifications(t, servicer)), subscribeArgs("--event", "GITHUB_EVENT_NAME_MERGEABILITY_CHANGED")...)
	sent := received[*notificationspb.CreateSubscriptionRequest](&servicer.unaryLog)
	if len(sent) != 1 {
		t.Fatalf("%d creations, want 1", len(sent))
	}
	events := sent[0].GetSource().GetGithub().GetEvents()
	if len(events) != 1 || events[0].GetEvent() != notificationspb.GitHubEventName_GITHUB_EVENT_NAME_MERGEABILITY_CHANGED || len(events[0].GetActions()) != 0 {
		t.Errorf("events = %v, want only actionless mergeability_changed", events)
	}
}

func TestSubscribeSessionFlagWinsOverTheEnvironment(t *testing.T) {
	servicer := &notificationsServer{subscription: pullRequestSubscription(1, false)}
	env := notificationsEnv(serveNotifications(t, servicer))
	flag := "from-flag"
	invoke(env, subscribeArgs("--session", flag)...)
	delete(env, "AGENTPLANE_SESSION_ID")
	invoke(env, subscribeArgs("--session", flag)...)
	code, _, _ := invoke(env, subscribeArgs()...)
	sent := received[*notificationspb.CreateSubscriptionRequest](&servicer.unaryLog)
	if len(sent) != 2 || sent[0].GetSessionId() != "from-flag" || sent[1].GetSessionId() != "from-flag" || code != 2 {
		t.Errorf("%d creations; want the flag used with or without the variable, and exit 2 without either (got %d)", len(sent), code)
	}
}

func TestSubscribeToACancelledKeyExitsConflict(t *testing.T) {
	code, stdout, stderr := invoke(notificationsEnv(serveNotifications(t, &notificationsServer{subscription: pullRequestSubscription(3, true)})), append(subscribeArgs(), "--json")...)
	if got := errorOf(t, stderr); code != 4 || stdout != "" || got.Code != "ALREADY_EXISTS" || got.Source != "client" {
		t.Errorf("exit %d, stdout %q, envelope %+v; want exit 4 and empty stdout", code, stdout, got)
	}
}

func TestSubscribeWithAChangedLifetimeExitsConflict(t *testing.T) {
	servicer := &notificationsServer{err: status.Error(codes.AlreadyExists, "idempotency key reused with different arguments")}
	code, stdout, stderr := invoke(notificationsEnv(serveNotifications(t, servicer)), append(subscribeArgs(), "--json")...)
	if got := errorOf(t, stderr); code != 4 || stdout != "" || got.Code != "ALREADY_EXISTS" || got.Source != "grpc" {
		t.Errorf("exit %d, stdout %q, envelope %+v; want exit 4 ALREADY_EXISTS from the service", code, stdout, got)
	}
}

func TestSubscribeToARetiredInboxExitsRefusedNamingTheCode(t *testing.T) {
	servicer := &notificationsServer{err: status.Error(codes.FailedPrecondition, "inbox is retired")}
	code, stdout, stderr := invoke(notificationsEnv(serveNotifications(t, servicer)), append(subscribeArgs(), "--json")...)
	got := errorOf(t, stderr)
	if code != 1 || stdout != "" || got.Code != "FAILED_PRECONDITION" || got.Message != "inbox is retired" {
		t.Errorf("exit %d, stdout %q, envelope %+v; want exit 1 naming FAILED_PRECONDITION, not the 400 it arrives as", code, stdout, got)
	}
}

func TestAGitHubRateLimitCarriesItsRetryDelay(t *testing.T) {
	limited, err := status.New(codes.Unavailable, "GitHub rate limit").WithDetails(&errdetails.RetryInfo{RetryDelay: durationpb.New(30 * time.Second)})
	if err != nil {
		t.Fatal(err)
	}
	env := notificationsEnv(serveNotifications(t, &notificationsServer{err: limited.Err()}))
	code, stdout, stderr := invoke(env, append(subscribeArgs(), "--json")...)
	got := errorOf(t, stderr)
	if code != 3 || stdout != "" || got.Code != "UNAVAILABLE" || got.RetryAfterSeconds == nil || *got.RetryAfterSeconds != 30 {
		t.Errorf("exit %d, stdout %q, envelope %+v; want exit 3 UNAVAILABLE retrying after 30 seconds", code, stdout, got)
	}
	if _, _, text := invoke(env, subscribeArgs()...); !strings.Contains(text, "retry after 30s") {
		t.Errorf("text stderr %q does not say when to retry", text)
	}
}

func TestRenewPatchesWithTheVersionJustRead(t *testing.T) {
	servicer := &notificationsServer{subscription: pullRequestSubscription(4, false)}
	servicer.renewed = pullRequestSubscription(5, false)
	code, stdout, _ := invoke(notificationsEnv(serveNotifications(t, servicer)), "notifications", "renew", subscriptionID, "--lifetime-days", "30", "--json")
	renewals := received[*dispatcherpb.RenewSubscriptionRequest](&servicer.unaryLog)
	if code != 0 || len(renewals) != 1 || len(received[*dispatcherpb.GetSubscriptionRequest](&servicer.unaryLog)) != 1 {
		t.Fatalf("exit %d, %d renewals, stdout %q", code, len(renewals), stdout)
	}
	if got := renewals[0]; got.GetSubscription().GetSubscriptionId() != subscriptionID || got.GetVersion() != 4 || got.GetLifetimeDays() != 30 {
		t.Errorf("renewal = %v, want %s at version 4 for 30 days", got, subscriptionID)
	}
	if got := decodeObject(t, stdout); got["version"] != "5" {
		t.Errorf("stdout %v, want the renewed subscription at version 5 (int64 is a string in JSON)", got)
	}
}

func TestRenewOfAStaleVersionExitsConflict(t *testing.T) {
	servicer := &notificationsServer{subscription: pullRequestSubscription(4, false)}
	servicer.renewErr = status.Error(codes.Aborted, "version changed")
	code, stdout, stderr := invoke(notificationsEnv(serveNotifications(t, servicer)), "notifications", "renew", subscriptionID, "--json")
	if got := errorOf(t, stderr); code != 4 || stdout != "" || got.Code != "ABORTED" {
		t.Errorf("exit %d, stdout %q, envelope %+v; want exit 4 ABORTED", code, stdout, got)
	}
}

func TestCancelSubscriptionDeletesIt(t *testing.T) {
	servicer := &notificationsServer{subscription: pullRequestSubscription(2, true)}
	code, stdout, _ := invoke(notificationsEnv(serveNotifications(t, servicer)), "notifications", "cancel", subscriptionID, "--json")
	cancelled := received[*dispatcherpb.CancelSubscriptionRequest](&servicer.unaryLog)
	if code != 0 || len(cancelled) != 1 || cancelled[0].GetSubscriptionId() != subscriptionID || decodeObject(t, stdout)["cancelled"] != true {
		t.Errorf("exit %d, cancellations %v, stdout %q", code, cancelled, stdout)
	}
}

func TestSubscriptionOfAnotherAccountExitsNotFound(t *testing.T) {
	servicer := &notificationsServer{err: status.Error(codes.NotFound, "subscription not found")}
	if code, stdout, _ := invoke(notificationsEnv(serveNotifications(t, servicer)), "notifications", "subscription", subscriptionID); code != 5 || stdout != "" {
		t.Errorf("exit %d, stdout %q; want exit 5", code, stdout)
	}
}

func TestSubscriptionTextNamesItsSource(t *testing.T) {
	subscription := func(source *notificationspb.Source) *dispatcherpb.MailboxSubscription {
		shown := pullRequestSubscription(3, true)
		shown.Source = source
		return shown
	}
	github := func(subject *notificationspb.GitHubSubject) *notificationspb.Source {
		return &notificationspb.Source{Provider: &notificationspb.Source_Github{Github: &notificationspb.GitHubSource{Repository: "owner/repo", Subject: subject}}}
	}
	cancelledIssue := subscription(github(&notificationspb.GitHubSubject{Subject: &notificationspb.GitHubSubject_Issue{Issue: &notificationspb.IssueSubject{Number: 12}}}))
	for _, tc := range []struct {
		name         string
		subscription *dispatcherpb.MailboxSubscription
		want         []string
	}{
		{"pull request", pullRequestSubscription(3, false), []string{subscriptionID, "github owner/repo pull_request:7", "v3", "expires 2026-01-08T00:00:00Z"}},
		{"cancelled issue", cancelledIssue, []string{"github owner/repo issue:12", "cancelled"}},
		{"branch", subscription(github(&notificationspb.GitHubSubject{Subject: &notificationspb.GitHubSubject_Branch{Branch: &notificationspb.BranchSubject{Name: "feature/x"}}})), []string{"branch:feature/x"}},
		{"commit", subscription(github(&notificationspb.GitHubSubject{Subject: &notificationspb.GitHubSubject_Commit{Commit: &notificationspb.CommitSubject{Sha: strings.Repeat("a", 40)}}})), []string{"commit:" + strings.Repeat("a", 40)}},
		{"action request", subscription(&notificationspb.Source{Provider: &notificationspb.Source_Actions{Actions: &notificationspb.ActionsSource{RequestId: "request-a"}}}), []string{"actions request-a"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			code, stdout, stderr := invoke(notificationsEnv(serveNotifications(t, &notificationsServer{subscription: tc.subscription})), "notifications", "subscription", subscriptionID)
			if code != 0 {
				t.Fatalf("exit %d, stderr %q", code, stderr)
			}
			for _, want := range tc.want {
				if !strings.Contains(stdout, want) {
					t.Errorf("stdout %q does not contain %q", stdout, want)
				}
			}
		})
	}
}

func TestSubscriptionsFollowPagesOf128(t *testing.T) {
	const total = 300
	ids := make([]string, total)
	for i := range ids {
		ids[i] = fmt.Sprintf("00000000-0000-0000-0000-%012d", i+1)
	}
	servicer := &notificationsServer{list: func(request *dispatcherpb.ListSubscriptionsRequest) []*dispatcherpb.MailboxSubscription {
		start := int(request.GetAfterVersion())
		var page []*dispatcherpb.MailboxSubscription
		for i, id := range ids[start:min(start+128, total)] {
			subscription := pullRequestSubscription(int64(start+i+1), false)
			subscription.SubscriptionId = id
			page = append(page, subscription)
		}
		return page
	}}
	env := notificationsEnv(serveNotifications(t, servicer))
	for _, tc := range []struct {
		args []string
		want int
	}{{[]string{"--limit", "0"}, total}, {nil, 50}, {[]string{"--limit", "130"}, 130}, {[]string{"--after", "100", "--limit", "0"}, total - 100}} {
		code, stdout, _ := invoke(env, append([]string{"notifications", "subscriptions", "--json"}, tc.args...)...)
		if got := jsonLines(t, stdout); code != 0 || len(got) != tc.want || got[0]["sessionId"] == nil {
			t.Errorf("%v: exit %d with %d subscriptions, want %d", tc.args, code, len(got), tc.want)
		}
	}
}

func TestSubscribeRequiresSessionID(t *testing.T) {
	servicer := &notificationsServer{subscription: pullRequestSubscription(1, false)}
	env := notificationsEnv(serveNotifications(t, servicer))
	delete(env, "AGENTPLANE_SESSION_ID")
	if code, stdout, _ := invoke(env, subscribeArgs()...); code != 2 || stdout != "" {
		t.Errorf("exit %d, stdout %q; want exit 2 without AGENTPLANE_SESSION_ID", code, stdout)
	}
	if sent := received[*notificationspb.CreateSubscriptionRequest](&servicer.unaryLog); len(sent) != 0 {
		t.Errorf("%d creations after bad destinations, want none", len(sent))
	}
}

func TestSubscriptionsRejectInvalidRenderedTimestampWithoutPartialText(t *testing.T) {
	first := pullRequestSubscription(1, false)
	first.SubscriptionId = "subscription-1"
	second := pullRequestSubscription(1, false)
	second.SubscriptionId = "subscription-2"
	second.ExpiresAt = &timestamppb.Timestamp{Seconds: 253402300800}
	servicer := &notificationsServer{list: func(*dispatcherpb.ListSubscriptionsRequest) []*dispatcherpb.MailboxSubscription {
		return []*dispatcherpb.MailboxSubscription{first, second}
	}}

	code, stdout, stderr := invoke(notificationsEnv(serveNotifications(t, servicer)), "notifications", "subscriptions", "--limit", "0")
	if code != 1 || stdout != "" || !strings.Contains(stderr, "INTERNAL") {
		t.Fatalf("exit %d, stdout %q, stderr %q; want invalid timestamp and no partial output", code, stdout, stderr)
	}
}

func TestNotificationClientOmitsBearerWhenCredentialIsUnset(t *testing.T) {
	servicer := &notificationsServer{subscription: pullRequestSubscription(1, false)}
	env := notificationsEnv(serveNotifications(t, servicer))
	delete(env, "AGENTPLANE_SESSIONS_CREDENTIAL")
	code, _, stderr := invoke(env, "notifications", "subscriptions", "--limit", "1", "--json")
	if code != 0 {
		t.Fatalf("subscriptions: exit %d: %s", code, stderr)
	}
	if len(servicer.authorization()) != 0 {
		t.Fatalf("authorization = %v; want no bearer when the gRPC credential is unset", servicer.authorization())
	}
}

type subscriptionDispatcher struct {
	dispatcherpb.UnimplementedSessionDispatcherServiceServer
	unaryLog
}

func (s *subscriptionDispatcher) ListSubscriptions(_ context.Context, r *dispatcherpb.ListSubscriptionsRequest) (*dispatcherpb.ListSubscriptionsResponse, error) {
	if r.SessionId != "other-session" || r.AfterVersion != 57 {
		return nil, status.Error(codes.InvalidArgument, "wrong Session or cursor")
	}
	return &dispatcherpb.ListSubscriptionsResponse{Subscriptions: []*dispatcherpb.MailboxSubscription{{SessionId: r.SessionId, SubscriptionId: subscriptionID, Version: 112, Source: pullRequestSubscription(1, false).Source, ExpiresAt: timestamppb.Now()}}}, nil
}

func TestDispatcherSubscriptionCursorAndNoFallback(t *testing.T) {
	f := new(subscriptionDispatcher)
	srv := f.newServer()
	dispatcherpb.RegisterSessionDispatcherServiceServer(srv, f)
	old := &notificationsServer{subscription: pullRequestSubscription(1, false)}
	legacy := serveNotifications(t, old)
	env := listService(notificationsEnv(legacy), "sessions", "http://"+grpcserver.Serve(t, srv))
	env["AGENTPLANE_NOTIFICATIONS_GRPC_URL"] = legacy
	code, out, stderr := invoke(env, "notifications", "subscriptions", "--session", "other-session", "--after", "57", "--limit", "1")
	if code != 0 || !strings.Contains(out, subscriptionID) || !strings.Contains(stderr, "--after 112") {
		t.Fatalf("list: %d %s %s", code, out, stderr)
	}
	if code, _, _ := invoke(env, "notifications", "cancel", subscriptionID); code == 0 {
		t.Fatal("unimplemented Dispatcher cancellation fell back to legacy backend")
	}
}

func TestSubscribeSession(t *testing.T) {
	const watched = "77ce0f32-0065-49da-b32c-c875019c7afe"
	server := &notificationsServer{subscription: &dispatcherpb.MailboxSubscription{
		SubscriptionId: subscriptionID, Source: &notificationspb.Source{Provider: &notificationspb.Source_Session{Session: &notificationspb.SessionSource{SessionId: watched}}},
	}}
	env := notificationsEnv(serveNotifications(t, server))
	for _, bad := range []struct {
		flags []string
		want  string
	}{
		{nil, "at least one --event is required"},
		{[]string{"--event", "turn_ended"}, "wants a full SessionEventName"},
		{[]string{"--event", "session_event_name_turn_ended"}, "wants a full SessionEventName"},
		{[]string{"--event", "SESSION_EVENT_NAME_NOT_AN_EVENT"}, "wants a full SessionEventName"},
		{[]string{"--event", "SESSION_EVENT_NAME_UNSPECIFIED"}, "wants a full SessionEventName"},
	} {
		code, _, stderr := invoke(env, append([]string{"notifications", "subscribe", "session", watched}, bad.flags...)...)
		if code != 2 || !strings.Contains(stderr, bad.want) {
			t.Fatalf("flags %v: exit %d: %s", bad.flags, code, stderr)
		}
	}
	for _, extra := range [][]string{nil, {"--key", "follow", "--session", "recipient", "--lifetime-days", "3"}} {
		code, out, stderr := invoke(env, append([]string{"notifications", "subscribe", "session", watched, "--event", "SESSION_EVENT_NAME_TURN_ENDED", "--event", "SESSION_EVENT_NAME_FAILED"}, extra...)...)
		if code != 0 || !strings.Contains(out, "session "+watched) {
			t.Fatalf("exit %d: %s %s", code, out, stderr)
		}
	}
	calls := received[*notificationspb.CreateSubscriptionRequest](&server.unaryLog)
	wantEvents := []notificationspb.SessionEventName{
		notificationspb.SessionEventName_SESSION_EVENT_NAME_TURN_ENDED,
		notificationspb.SessionEventName_SESSION_EVENT_NAME_FAILED,
	}
	if len(calls) != 2 || calls[0].SessionId != "test-session" || calls[0].IdempotencyKey != "session:"+watched ||
		calls[0].Source.GetSession().GetSessionId() != watched ||
		!slices.Equal(calls[0].Source.GetSession().GetEvents(), wantEvents) || calls[0].LifetimeDays != nil ||
		calls[1].SessionId != "recipient" || calls[1].IdempotencyKey != "follow" || calls[1].GetLifetimeDays() != 3 {
		t.Fatalf("requests: %v", calls)
	}
}
