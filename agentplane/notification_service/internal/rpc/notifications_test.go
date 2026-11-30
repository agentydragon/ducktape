package rpc

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/notification_service/internal/sourceadapter"
	githubmodel "github.com/agentydragon/ducktape/agentplane/notification_service/internal/sources/github/model" // Distinguishes GitHub-owned types from common notification model types.

	"github.com/agentydragon/ducktape/agentplane/notification_service/api/notifications/notificationspb"
	inboxstore "github.com/agentydragon/ducktape/agentplane/notification_service/internal/inbox"
	"github.com/agentydragon/ducktape/agentplane/notification_service/internal/sources/github/client"
	"github.com/agentydragon/ducktape/agentplane/notification_service/model"
	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"
	dispatcherpb "github.com/agentydragon/ducktape/agentplane/session_dispatcher/dispatcher/api/session/session_dispatcherpb"
	"github.com/google/uuid"
	"google.golang.org/genproto/googleapis/rpc/errdetails"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
)

func TestCreateSubscriptionFollowsAnActionRequest(t *testing.T) {
	server := newServer(t)
	request := createRequest("create")
	response, err := server.client.CreateSubscription(bearing(t, identityCaller), request)
	if err != nil {
		t.Fatal(err)
	}
	subscription := response.GetSubscription()
	if _, err := uuid.Parse(subscription.GetId()); err != nil {
		t.Errorf("id %q: %v", subscription.GetId(), err)
	}
	if subscription.GetVersion() != 1 || subscription.GetCancelled() || subscription.GetIdempotencyKey() != "create" ||
		!proto.Equal(subscription.GetSource(), request.GetSource()) || subscription.GetGithub() != nil {
		t.Errorf("subscription = %v", subscription)
	}
	if lifetime := time.Until(subscription.GetExpiresAt().AsTime()); lifetime < 6*24*time.Hour || lifetime > 7*24*time.Hour {
		t.Errorf("a request naming no lifetime expires in %v, want 7 days", lifetime)
	}
	// The Action Service was asked, as the caller, whether it may follow the request.
	source := request.GetSource().GetActions()
	owner := model.Identity{Name: server.identity.GetName(), UID: server.identity.GetUid()}
	if got := server.actions.asked(); len(got) != 1 || got[0].owner.Identity != owner ||
		got[0].requestID != uuid.MustParse(source.GetRequestId()) || got[0].afterSequence != 0 {
		t.Errorf("Action Service asked %v, want %v's request %s", got, owner, source.GetRequestId())
	}

	if subscription.GetSessionId() == "" {
		t.Errorf("subscription = %v names no Session", subscription)
	}
}

func TestCreateSubscriptionReplaysItsIdempotencyKey(t *testing.T) {
	server := newServer(t)
	request := createRequest("replay")
	first, err := server.client.CreateSubscription(bearing(t, identityCaller), request)
	if err != nil {
		t.Fatal(err)
	}
	replayed, err := server.client.CreateSubscription(bearing(t, identityCaller), request)
	if err != nil {
		t.Fatal(err)
	}
	if !proto.Equal(replayed.GetSubscription(), first.GetSubscription()) {
		t.Errorf("replay = %v, want %v", replayed, first)
	}
	other := createRequest("replay")
	_, err = server.client.CreateSubscription(bearing(t, identityCaller), other)
	requireCode(t, err, codes.AlreadyExists)
}

func TestSessionAddressedCreationRetainsAnExistingSubscriptionAndInbox(t *testing.T) {
	s := newServer(t)
	request := createRequest("retained-subscription")
	source, err := sourceBody(request.GetSource())
	if err != nil {
		t.Fatal(err)
	}
	identity := model.Identity{Name: s.identity.GetName(), UID: s.identity.GetUid()}
	previous, err := s.store.Subscribe(t.Context(), inboxstore.Owner{Identity: identity}, sourceadapter.Subscribe{
		SessionID: testSession, IdempotencyKey: request.GetIdempotencyKey(), Source: source, LifetimeDays: 7,
	}, sourceadapter.ActionsAuthorization{})
	if err != nil {
		t.Fatal(err)
	}
	stored, err := subscriptionView(previous)
	if err != nil {
		t.Fatal(err)
	}
	s.record(t, stored, 2)
	retried, err := s.client.CreateSubscription(bearing(t, identityCaller), request)
	if err != nil || retried.GetSubscription().GetId() != stored.GetId() || retried.GetSubscription().GetSessionId() != stored.GetSessionId() {
		t.Fatalf("retained subscription = %v, %v", retried, err)
	}
	owner := inboxstore.Owner{Identity: identity}
	inboxID, err := s.store.InboxIDForSession(t.Context(), owner, stored.GetSessionId())
	if err != nil {
		t.Fatal(err)
	}
	page, err := s.store.Read(t.Context(), owner, inboxID, 0, 128)
	if err != nil || page.Inbox.LastCursor != 2 || len(page.Entries) != 2 {
		t.Fatalf("retained inbox = %v, %v", page, err)
	}
}

func TestCreateSubscriptionRefusesWhatTheCallerCannotFollowAndStoresNothing(t *testing.T) {
	cases := []struct {
		name string
		// token defaults to the test Identity's workload.
		token  string
		change func(*notificationspb.CreateSubscriptionRequest)
		want   codes.Code
	}{
		{"another Identity", otherIdentityCaller, func(*notificationspb.CreateSubscriptionRequest) {}, codes.NotFound},
		{"no Session", "", func(r *notificationspb.CreateSubscriptionRequest) { r.SessionId = "missing-session" }, codes.NotFound},
		{"no source", "", func(r *notificationspb.CreateSubscriptionRequest) { r.Source = nil }, codes.InvalidArgument},
		{"Action request that is no UUID", "", func(r *notificationspb.CreateSubscriptionRequest) { r.Source.GetActions().RequestId = "request" }, codes.InvalidArgument},
		{"negative sequence", "", func(r *notificationspb.CreateSubscriptionRequest) { r.Source.GetActions().AfterSequence = -1 }, codes.InvalidArgument},
		{"no idempotency key", "", func(r *notificationspb.CreateSubscriptionRequest) { r.IdempotencyKey = "" }, codes.InvalidArgument},
		{"empty Session ID", "", func(r *notificationspb.CreateSubscriptionRequest) { r.SessionId = "" }, codes.InvalidArgument},
		{"lifetime below a day", "", func(r *notificationspb.CreateSubscriptionRequest) { r.LifetimeDays = proto.Int32(0) }, codes.InvalidArgument},
		{"lifetime beyond 30 days", "", func(r *notificationspb.CreateSubscriptionRequest) { r.LifetimeDays = proto.Int32(31) }, codes.InvalidArgument},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			server := newServer(t)
			request := createRequest("refused")
			c.change(request)
			token := c.token
			if token == "" {
				token = identityCaller
			}
			_, err := server.client.CreateSubscription(bearing(t, token), request)
			requireCode(t, err, c.want)
			if len(server.actions.asked()) != 0 {
				t.Errorf("Action Service asked about a subscription that was refused before: %v", server.actions.asked())
			}
			listed, err := server.client.ListSubscriptions(bearing(t, token), &notificationspb.ListSubscriptionsRequest{})
			if err != nil {
				t.Fatal(err)
			}
			if len(listed.GetSubscriptions()) != 0 {
				t.Errorf("a refused creation left %v", listed.GetSubscriptions())
			}
		})
	}
}

func TestCreateSubscriptionAnswersAFaultOfACollaboratorWithoutItsText(t *testing.T) {
	cases := []struct {
		name  string
		fail  func(testServer, error)
		cause error
		want  codes.Code
	}{
		{"Dispatcher unreachable", func(s testServer, err error) { s.openings.err = err }, errors.New("dial dispatcher-secret-host"), codes.Unavailable},
		{"Action request of another account", func(s testServer, err error) { s.actions.failWith(err) }, inboxstore.ErrNotFound, codes.NotFound},
		{"Action Service unreachable", func(s testServer, err error) { s.actions.failWith(err) }, errors.New("dial actions-secret-host"), codes.Unavailable},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			server := newServer(t)
			c.fail(server, c.cause)
			_, err := server.client.CreateSubscription(bearing(t, identityCaller), createRequest("faulted"))
			requireCode(t, err, c.want)
			if strings.Contains(status.Convert(err).Message(), "secret") {
				t.Errorf("the client was told %q", status.Convert(err).Message())
			}
			listed, err := server.client.ListSubscriptions(bearing(t, identityCaller), &notificationspb.ListSubscriptionsRequest{})
			if err != nil || len(listed.GetSubscriptions()) != 0 {
				t.Errorf("listed %v, %v", listed, err)
			}
		})
	}
}

func TestSubscriptionCreationAuthorizesTheRecordedSessionIdentity(t *testing.T) {
	for _, test := range []struct {
		name    string
		session func(testServer) *dispatcherpb.Session
	}{
		{name: "no Dispatcher record", session: func(testServer) *dispatcherpb.Session { return nil }},
		{name: "different Session ID", session: func(testServer) *dispatcherpb.Session {
			return nativeSession("another-session", sandboxName, sandboxUID)
		}},
		{name: "no recorded Identity", session: func(testServer) *dispatcherpb.Session {
			return &dispatcherpb.Session{SessionId: testSession}
		}},
		{name: "different Identity", session: func(testServer) *dispatcherpb.Session {
			return sessionWithIdentity(testSession, sandboxName, sandboxUID, &identitypb.Identity{Name: "another-identity", Uid: "another-uid"})
		}},
		{name: "stale Identity UID", session: func(s testServer) *dispatcherpb.Session {
			return sessionWithIdentity(testSession, sandboxName, sandboxUID, &identitypb.Identity{Name: s.identity.GetName(), Uid: "replacement-uid"})
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			s := newServer(t)
			s.openings.sessions[testSession] = test.session(s)
			_, err := s.client.CreateSubscription(bearing(t, identityCaller), createRequest("fenced-opening"))
			requireCode(t, err, codes.NotFound)
			s.requireNoInbox(t)
			if len(s.actions.asked()) != 0 {
				t.Fatal("rejected Session reached source authorization")
			}
		})
	}
}

func TestACallThatOutlastsTheRequestTimeoutFails(t *testing.T) {
	server := newServer(t, func(c *serverConfig) { c.requestTimeout = 100 * time.Millisecond })
	server.openings.hangs = true
	_, err := server.client.CreateSubscription(bearing(t, identityCaller), createRequest("hangs"))
	requireCode(t, err, codes.DeadlineExceeded)
}

func githubRequest(key string) *notificationspb.CreateSubscriptionRequest {
	request := createRequest(key)
	request.Source = &notificationspb.Source{Provider: &notificationspb.Source_Github{Github: &notificationspb.GitHubSource{
		Repository: "test-owner/test-repo",
		Subject: &notificationspb.GitHubSubject{Subject: &notificationspb.GitHubSubject_PullRequest{
			PullRequest: &notificationspb.PullRequestSubject{Number: 7},
		}},
		Events: []*notificationspb.GitHubEventFilter{
			{Event: notificationspb.GitHubEventName_GITHUB_EVENT_NAME_PULL_REQUEST, Actions: []string{"opened", "closed"}},
			{Event: notificationspb.GitHubEventName_GITHUB_EVENT_NAME_CHECK_RUN},
		},
	}}}
	return request
}

func TestCreateSubscriptionFollowsAGitHubSubjectUnderTheAccessItWasAuthorizedWith(t *testing.T) {
	server := newServer(t)
	request := githubRequest("github")
	response, err := server.client.CreateSubscription(bearing(t, identityCaller), request)
	if err != nil {
		t.Fatal(err)
	}
	subscription := response.GetSubscription()
	// The store keeps event filters in a canonical order, filters by event name and actions alphabetically.
	canonical := proto.Clone(request.GetSource()).(*notificationspb.Source)
	events := canonical.GetGithub().GetEvents()
	events[0], events[1] = events[1], events[0]
	slices.Sort(events[1].Actions)
	if !proto.Equal(subscription.GetSource(), canonical) {
		t.Errorf("source = %v, want %v", subscription.GetSource(), canonical)
	}
	access := subscription.GetGithub().GetAccess()
	if len(access) != 1 || access[0].GetAppId() != 11 || access[0].GetInstallationId() != 22 || access[0].GetRepositoryId() != 33 {
		t.Errorf("access = %v", access)
	}
	sources := server.github.authorized()
	if len(sources) != 1 || sources[0].Repository != "test-owner/test-repo" || sources[0].Subject != (githubmodel.PullRequestSubject{Number: 7}) {
		t.Errorf("GitHub was asked to authorize %v", sources)
	}
}

func TestCreateSubscriptionRefusesAGitHubSourceWhileTheProviderIsOff(t *testing.T) {
	server := newServer(t, func(c *serverConfig) { c.githubDisabled = true })
	_, err := server.client.CreateSubscription(bearing(t, identityCaller), githubRequest("disabled"))
	requireCode(t, err, codes.PermissionDenied)
	// An Action request is not a GitHub source.
	if _, err := server.client.CreateSubscription(bearing(t, identityCaller), createRequest("actions")); err != nil {
		t.Fatal(err)
	}
}

func TestCreateSubscriptionMapsWhatGitHubRefusesToStatusCodes(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want codes.Code
	}{
		{"access lost", &client.AccessError{StatusCode: 403}, codes.PermissionDenied},
		{"installation missing", &client.NotInstalledError{AccessError: client.AccessError{StatusCode: 404}}, codes.PermissionDenied},
		{"installation suspended", &client.SuspendedError{AccessError: client.AccessError{StatusCode: 403}}, codes.PermissionDenied},
		{"repository changed", &client.SourceChangedError{Reason: "the repository was renamed"}, codes.PermissionDenied},
		{"rate limited", &client.RateLimitedError{StatusCode: 429, RetrySeconds: 42}, codes.Unavailable},
		{"unexpected status", &client.StatusError{StatusCode: 502}, codes.Unavailable},
		{"no response", &client.TransportError{Err: errors.New("dial github-secret-host")}, codes.Unavailable},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			server := newServer(t)
			server.github.failWith(c.err)
			_, err := server.client.CreateSubscription(bearing(t, identityCaller), githubRequest("refused"))
			requireCode(t, err, c.want)
			if strings.Contains(status.Convert(err).Message(), "secret") {
				t.Errorf("the client was told %q", status.Convert(err).Message())
			}
			var retry *errdetails.RetryInfo
			for _, detail := range status.Convert(err).Details() {
				if info, ok := detail.(*errdetails.RetryInfo); ok {
					retry = info
				}
			}
			limited := &client.RateLimitedError{}
			if errors.As(c.err, &limited) {
				if retry.GetRetryDelay().AsDuration() != 42*time.Second {
					t.Errorf("retry delay = %v, want 42s", retry.GetRetryDelay().AsDuration())
				}
			} else if retry != nil {
				t.Errorf("retry info %v on a failure that is not a rate limit", retry)
			}
			listed, err := server.client.ListSubscriptions(bearing(t, identityCaller), &notificationspb.ListSubscriptionsRequest{})
			if err != nil || len(listed.GetSubscriptions()) != 0 {
				t.Errorf("listed %v, %v", listed, err)
			}
		})
	}
}

func TestRenewAndCancelFollowTheSubscriptionsVersion(t *testing.T) {
	server := newServer(t)
	created := server.subscribe(t, "renew")
	renewed, err := server.client.RenewSubscription(bearing(t, identityCaller), &notificationspb.RenewSubscriptionRequest{
		SubscriptionId: created.GetId(), Version: created.GetVersion(), LifetimeDays: proto.Int32(30),
	})
	if err != nil {
		t.Fatal(err)
	}
	subscription := renewed.GetSubscription()
	if subscription.GetVersion() != 2 || !subscription.GetExpiresAt().AsTime().After(created.GetExpiresAt().AsTime()) ||
		!proto.Equal(subscription.GetSource(), created.GetSource()) {
		t.Errorf("renewed = %v, created %v", subscription, created)
	}
	got, err := server.client.GetSubscription(bearing(t, identityCaller), &notificationspb.GetSubscriptionRequest{SubscriptionId: created.GetId()})
	if err != nil {
		t.Fatal(err)
	}
	listed, err := server.client.ListSubscriptions(bearing(t, identityCaller), &notificationspb.ListSubscriptionsRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if !proto.Equal(got.GetSubscription(), subscription) || len(listed.GetSubscriptions()) != 1 || !proto.Equal(listed.GetSubscriptions()[0], subscription) {
		t.Errorf("get = %v, list = %v, want %v", got, listed, subscription)
	}

	// A renewal of a version that has moved on is refused, as is a renewal of a cancelled subscription.
	_, err = server.client.RenewSubscription(bearing(t, identityCaller), &notificationspb.RenewSubscriptionRequest{
		SubscriptionId: created.GetId(), Version: created.GetVersion(),
	})
	requireCode(t, err, codes.Aborted)
	cancelled, err := server.client.CancelSubscription(bearing(t, identityCaller), &notificationspb.CancelSubscriptionRequest{SubscriptionId: created.GetId()})
	if err != nil {
		t.Fatal(err)
	}
	if !cancelled.GetSubscription().GetCancelled() {
		t.Errorf("cancelled = %v", cancelled)
	}
	_, err = server.client.RenewSubscription(bearing(t, identityCaller), &notificationspb.RenewSubscriptionRequest{
		SubscriptionId: created.GetId(), Version: cancelled.GetSubscription().GetVersion(),
	})
	requireCode(t, err, codes.Aborted)
	again, err := server.client.CancelSubscription(bearing(t, identityCaller), &notificationspb.CancelSubscriptionRequest{SubscriptionId: created.GetId()})
	if err != nil || !proto.Equal(again.GetSubscription(), cancelled.GetSubscription()) {
		t.Errorf("cancelling again = %v, %v", again, err)
	}
}

func TestRenewRefusesWhatIsNotAVersionOrALifetime(t *testing.T) {
	server := newServer(t)
	created := server.subscribe(t, "renew-invalid")
	for name, request := range map[string]*notificationspb.RenewSubscriptionRequest{
		"no UUID":     {SubscriptionId: "subscription", Version: 1},
		"no version":  {SubscriptionId: created.GetId()},
		"no lifetime": {SubscriptionId: created.GetId(), Version: 1, LifetimeDays: proto.Int32(0)},
		"too long":    {SubscriptionId: created.GetId(), Version: 1, LifetimeDays: proto.Int32(31)},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := server.client.RenewSubscription(bearing(t, identityCaller), request)
			requireCode(t, err, codes.InvalidArgument)
		})
	}
}

func TestListSubscriptionsContinuesAfterTheLastIDOfAPage(t *testing.T) {
	server := newServer(t)
	for _, key := range []string{"first", "second", "third"} {
		server.subscribe(t, key)
	}
	all, err := server.client.ListSubscriptions(bearing(t, identityCaller), &notificationspb.ListSubscriptionsRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if len(all.GetSubscriptions()) != 3 {
		t.Fatalf("listed %v", all)
	}
	after := all.GetSubscriptions()[0].GetId()
	rest, err := server.client.ListSubscriptions(bearing(t, identityCaller), &notificationspb.ListSubscriptionsRequest{AfterId: &after})
	if err != nil {
		t.Fatal(err)
	}
	if len(rest.GetSubscriptions()) != 2 || !proto.Equal(rest.GetSubscriptions()[0], all.GetSubscriptions()[1]) ||
		!proto.Equal(rest.GetSubscriptions()[1], all.GetSubscriptions()[2]) {
		t.Errorf("after %s listed %v, want the last two of %v", after, rest, all)
	}
	bad := "not-a-uuid"
	_, err = server.client.ListSubscriptions(bearing(t, identityCaller), &notificationspb.ListSubscriptionsRequest{AfterId: &bad})
	requireCode(t, err, codes.InvalidArgument)
}

// ownedCalls are the calls about a subscription, each of which only their owner may make.
func ownedCalls(server testServer, subscription *notificationspb.Subscription) map[string]func(context.Context) error {
	return map[string]func(context.Context) error{
		"GetSubscription": func(ctx context.Context) error {
			_, err := server.client.GetSubscription(ctx, &notificationspb.GetSubscriptionRequest{SubscriptionId: subscription.GetId()})
			return err
		},
		"RenewSubscription": func(ctx context.Context) error {
			_, err := server.client.RenewSubscription(ctx, &notificationspb.RenewSubscriptionRequest{SubscriptionId: subscription.GetId(), Version: 1})
			return err
		},
		"CancelSubscription": func(ctx context.Context) error {
			_, err := server.client.CancelSubscription(ctx, &notificationspb.CancelSubscriptionRequest{SubscriptionId: subscription.GetId()})
			return err
		},
	}
}

func TestAnotherIdentitySeesNoSubscriptionOfTheCaller(t *testing.T) {
	server := newServer(t)
	subscription := server.subscribe(t, "private")
	server.record(t, subscription, 1)
	stranger := func(t *testing.T) context.Context { return bearing(t, otherIdentityCaller) }

	subscriptions, err := server.client.ListSubscriptions(stranger(t), &notificationspb.ListSubscriptionsRequest{})
	requireCode(t, err, codes.OK)
	if err == nil && len(subscriptions.GetSubscriptions()) != 0 {
		t.Errorf("listed %v, %v", subscriptions, err)
	}
	for name, call := range ownedCalls(server, subscription) {
		t.Run(name, func(t *testing.T) { requireCode(t, call(stranger(t)), codes.NotFound) })
	}
	// None of it touched the owner's.
	if got, err := server.client.GetSubscription(bearing(t, identityCaller), &notificationspb.GetSubscriptionRequest{SubscriptionId: subscription.GetId()}); err != nil || got.GetSubscription().GetCancelled() {
		t.Errorf("owner's subscription = %v, %v", got, err)
	}
}

func TestSameIdentityInRecreatedSandboxStillOwnsItsSessionSubscriptions(t *testing.T) {
	server := newServer(t)
	subscription := server.subscribe(t, "predecessor")
	server.record(t, subscription, 1)
	server.recreateSandbox(t)

	subscriptions, err := server.client.ListSubscriptions(bearing(t, identityCaller), &notificationspb.ListSubscriptionsRequest{})
	if err != nil || len(subscriptions.GetSubscriptions()) != 1 || subscriptions.GetSubscriptions()[0].GetId() != subscription.GetId() {
		t.Errorf("listed %v, %v; want the Session subscription", subscriptions, err)
	}
	if _, err := server.client.GetSubscription(bearing(t, identityCaller), &notificationspb.GetSubscriptionRequest{SubscriptionId: subscription.GetId()}); err != nil {
		t.Fatalf("get subscription = %v", err)
	}
}

// A subscription's inbox is owned by the exact Identity incarnation recorded by the Session authority.
func TestASubscriptionEstablishesItsSessionsExecutionIdentityForTheInbox(t *testing.T) {
	server := newServer(t)
	identity := server.identity
	server.openings.sessions[testSession].Identity = identity
	response, err := server.client.CreateSubscription(bearing(t, identityCaller), createRequest("identity"))
	if err != nil {
		t.Fatal(err)
	}
	owned := func(uid string) []inboxstore.Inbox {
		t.Helper()
		inboxes, err := server.store.ListInboxes(t.Context(), inboxstore.Owner{Identity: model.Identity{Name: identity.Name, UID: uid}})
		if err != nil {
			t.Fatal(err)
		}
		return inboxes
	}
	if inboxes := owned(identity.Uid); len(inboxes) != 1 || inboxes[0].SessionID != response.GetSubscription().GetSessionId() {
		t.Fatalf("the Session's Identity owns %v, want the subscription's inbox", inboxes)
	}
	if inboxes := owned("test-successor-uid"); len(inboxes) != 0 {
		t.Fatalf("a same-named successor Identity owns %v", inboxes)
	}
}

func TestChangedSessionIdentityCannotCreateASubscription(t *testing.T) {
	server := newServer(t)
	subscription := server.subscribe(t, "identity-owner")
	owner := model.Identity{Name: server.identity.Name, UID: server.identity.Uid}
	server.record(t, subscription, 1)
	server.openings.sessions[testSession].Identity = &identitypb.Identity{Name: owner.Name, Uid: "replacement-uid"}

	askedActions := len(server.actions.asked())
	_, err := server.client.CreateSubscription(bearing(t, identityCaller), createRequest("replaced-identity"))
	requireCode(t, err, codes.NotFound)
	if len(server.actions.asked()) != askedActions {
		t.Fatal("Action source was read after the Session's recorded Identity changed")
	}
	retained, err := server.store.ListInboxes(t.Context(), inboxstore.Owner{Identity: owner})
	if err != nil || len(retained) != 1 || retained[0].SessionID != subscription.GetSessionId() {
		t.Fatalf("retained former Identity inbox = %v, %v", retained, err)
	}
}
