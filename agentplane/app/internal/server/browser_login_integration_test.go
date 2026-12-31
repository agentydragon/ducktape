package server

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"
	apppb "github.com/agentydragon/ducktape/agentplane/app/api/appservicepb"
	"github.com/agentydragon/ducktape/agentplane/app/appconfig"
	"github.com/agentydragon/ducktape/agentplane/app/internal/auth"
	"github.com/agentydragon/ducktape/agentplane/app/internal/auth/authtest"
	"github.com/agentydragon/ducktape/agentplane/app/internal/auth/session"
	"github.com/agentydragon/ducktape/agentplane/app/internal/drafts"
	drafthttp "github.com/agentydragon/ducktape/agentplane/app/internal/httpapi/drafts"
	metadatahttp "github.com/agentydragon/ducktape/agentplane/app/internal/httpapi/metadata"
	streamhttp "github.com/agentydragon/ducktape/agentplane/app/internal/httpapi/streams"
	"github.com/agentydragon/ducktape/agentplane/app/internal/metadata"
	dispatcherpb "github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/api/session_dispatcherpb"
	"github.com/agentydragon/ducktape/agentplane/testing/channeltest"
	"github.com/agentydragon/ducktape/agentplane/testing/grpcserver"
	"github.com/agentydragon/ducktape/agentplane/testing/postgres"
	testwakeups "github.com/agentydragon/ducktape/agentplane/testing/wakeups"
	"github.com/google/uuid"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
)

// loginDispatcher is the Dispatcher both behind the generated facade and as the Session reader
// of drafts and notices. Each WatchDispatches stream is named by its resume token.
type loginDispatcher struct {
	dispatcherpb.UnimplementedSessionDispatcherServiceServer
	mu       sync.Mutex
	sessions map[string]string // requested Session ID -> the Session ID the Dispatcher answers with
	ended    map[string]chan struct{}
}

func (d *loginDispatcher) GetSession(_ context.Context, request *dispatcherpb.GetSessionRequest) (*dispatcherpb.GetSessionResponse, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	answer, ok := d.sessions[request.GetSessionId()]
	if !ok {
		return nil, status.Error(codes.NotFound, "Session not found")
	}
	return &dispatcherpb.GetSessionResponse{Session: &dispatcherpb.Session{SessionId: answer}}, nil
}

func (d *loginDispatcher) setSession(id, answer string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.sessions[id] = answer
}

func (d *loginDispatcher) forgetSession(id string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	delete(d.sessions, id)
}

// streamEnded closes when the named upstream watch is canceled.
func (d *loginDispatcher) streamEnded(name string) chan struct{} {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.ended[name] == nil {
		d.ended[name] = make(chan struct{})
	}
	return d.ended[name]
}

func (d *loginDispatcher) WatchDispatches(request *dispatcherpb.WatchDispatchesRequest, stream grpc.ServerStreamingServer[dispatcherpb.WatchDispatchesResponse]) error {
	ended := d.streamEnded(request.GetResumeToken())
	if err := stream.Send(&dispatcherpb.WatchDispatchesResponse{Frame: &dispatcherpb.WatchDispatchesResponse_CaughtUp{CaughtUp: &dispatcherpb.CaughtUp{}}}); err != nil {
		return err
	}
	<-stream.Context().Done()
	close(ended)
	return status.FromContextError(stream.Context().Err()).Err()
}

// loginFixture serves two App replicas over one database behind one origin; X-Test-Replica picks
// the replica. Replica b caps notice history pages at one acknowledgement.
type loginFixture struct {
	url        string
	db         *sql.DB
	provider   *authtest.Provider
	dispatcher *loginDispatcher
}

func newLoginFixture(t *testing.T) *loginFixture {
	t.Helper()
	return newLoginFixtureWithChanges(t, nil)
}

func newLoginFixtureWithChanges(t *testing.T, changes auth.ChangeSource) *loginFixture {
	t.Helper()
	dsn := integrationDatabase.Clone(t)
	db := postgres.Open(t, dsn)
	f := &loginFixture{
		db: db, provider: authtest.NewProvider(t),
		dispatcher: &loginDispatcher{sessions: map[string]string{}, ended: map[string]chan struct{}{}},
	}
	backend := grpc.NewServer()
	dispatcherpb.RegisterSessionDispatcherServiceServer(backend, f.dispatcher)
	upstream := appFacadesForTest(t, grpcserver.Serve(t, backend), &appconfig.Settings{}).DispatcherHTTP
	replicas := map[string]http.Handler{}
	front := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		replicas[r.Header.Get("X-Test-Replica")].ServeHTTP(w, r)
	}))
	t.Cleanup(front.Close)
	f.url = front.URL
	for name, noticePageSize := range map[string]uint32{"a": 100, "b": 1} {
		source := changes
		if source == nil {
			source = testwakeups.NewHub(t, dsn, session.SessionUpdatesChannel)
		}
		authentication, err := auth.New(auth.Config{
			OIDC: &auth.OIDCConfig{
				Issuer: f.provider.Issuer(), ClientID: authtest.ClientID, ClientSecret: authtest.ClientSecret,
				SessionSecret: "test-session-secret", PublicBaseURL: front.URL,
				SessionMaxSeconds: 3600, SessionIdleSeconds: 3600, SessionActivityStepSeconds: 60,
			},
			Database: db, HTTPClient: f.provider.Client(),
			SessionChanges: source,
		})
		if err != nil {
			t.Fatal(err)
		}
		server := newHTTPServer(authentication)
		streamhttp.RegisterRoutes(server, server.DrainDone(), streamhttp.Dependencies{Auth: authentication, DispatcherHTTP: upstream})
		metadatahttp.NewHandler(metadatahttp.Dependencies{NoticePageSize: noticePageSize, Store: metadata.NewStore(db), Dispatcher: f.dispatcher}).RegisterRoutes(server)
		(&drafthttp.Handler{Store: drafts.NewStore(db), Dispatcher: f.dispatcher}).RegisterRoutes(server)
		replicas[name] = server.Handler(authentication)
	}
	return f
}

// loginBrowser holds one browser's cookies; on picks the replica its requests reach.
type loginBrowser struct {
	f   *loginFixture
	jar http.CookieJar
}

type replicaTransport struct {
	replica, origin string
}

func (r replicaTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	request = request.Clone(request.Context())
	request.Header.Set("X-Test-Replica", r.replica)
	request.Header.Set("Origin", r.origin)
	return http.DefaultTransport.RoundTrip(request)
}

func (f *loginFixture) browser(t *testing.T) *loginBrowser {
	t.Helper()
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	return &loginBrowser{f: f, jar: jar}
}

func (b *loginBrowser) on(replica string) *http.Client {
	return &http.Client{
		Jar: b.jar, Transport: replicaTransport{replica: replica, origin: b.f.url}, Timeout: 20 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

func (b *loginBrowser) request(t *testing.T, replica, method, target string, want int) *http.Response {
	t.Helper()
	if !strings.HasPrefix(target, "http") {
		target = b.f.url + target
	}
	request, err := http.NewRequestWithContext(t.Context(), method, target, nil)
	if err != nil {
		t.Fatal(err)
	}
	response, err := b.on(replica).Do(request)
	if err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	if response.StatusCode != want {
		t.Fatalf("%s %s on replica %s = %d, want %d", method, target, replica, response.StatusCode, want)
	}
	return response
}

func (b *loginBrowser) logIn(t *testing.T, replica string, identity authtest.Identity) {
	t.Helper()
	b.f.provider.SetNext(identity, "", 0)
	login := b.request(t, replica, http.MethodGet, "/auth/login", http.StatusFound)
	b.request(t, replica, http.MethodGet, b.f.provider.AuthorizationRedirect(t, login.Header.Get("Location")), http.StatusSeeOther)
}

func (b *loginBrowser) logOut(t *testing.T, replica string) {
	t.Helper()
	b.request(t, replica, http.MethodPost, "/auth/logout", http.StatusSeeOther)
}

// watchDispatches opens a Dispatcher watch through the facade, named by its resume token, and
// reads its caught_up.
func (b *loginBrowser) watchDispatches(t *testing.T, replica, name string) *connect.ServerStreamForClient[dispatcherpb.WatchDispatchesResponse] {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	t.Cleanup(cancel)
	client := connect.NewClient[dispatcherpb.WatchDispatchesRequest, dispatcherpb.WatchDispatchesResponse](
		b.on(replica), b.f.url+"/upstream/dispatcher"+dispatcherpb.SessionDispatcherService_WatchDispatches_FullMethodName)
	stream, err := client.CallServerStream(ctx, connect.NewRequest(&dispatcherpb.WatchDispatchesRequest{ResumeToken: name}))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { stream.Close() })
	if !stream.Receive() || stream.Msg().GetCaughtUp() == nil {
		t.Fatalf("%s watch opening: %v, %v", name, stream.Msg(), stream.Err())
	}
	return stream
}

func expectCanceled(t *testing.T, name string, stream *connect.ServerStreamForClient[dispatcherpb.WatchDispatchesResponse]) {
	t.Helper()
	if stream.Receive() || connect.CodeOf(stream.Err()) != connect.CodeCanceled {
		t.Fatalf("%s watch: %v, %v; want it canceled", name, stream.Msg(), stream.Err())
	}
}

// Delay the subscription failure until the browser has received its first frame.
type failingSessionChanges chan struct{}

func (fail failingSessionChanges) Subscribe(...string) (<-chan struct{}, func(), error) {
	<-fail
	return nil, nil, errors.New("test session notifications unavailable")
}

func TestDispatcherStreamEndsWhenLoginWatchFails(t *testing.T) {
	fail := make(failingSessionChanges)
	f := newLoginFixtureWithChanges(t, fail)
	release := sync.OnceFunc(func() { close(fail) })
	t.Cleanup(release)
	browser := f.browser(t)
	browser.logIn(t, "a", authtest.Identity{Subject: "test-subject", Username: "test-operator"})
	stream := browser.watchDispatches(t, "a", "watch-failure")
	release()
	channeltest.ClosedWithin(t, 5*time.Second, f.dispatcher.streamEnded("watch-failure"), "upstream cancellation after login watch failure")
	expectCanceled(t, "watch-failure", stream)
}

func TestDispatcherStreamsEndWithTheirOwnBrowserLogin(t *testing.T) {
	f := newLoginFixture(t)
	first, second := f.browser(t), f.browser(t)
	first.logIn(t, "a", authtest.Identity{Subject: "test-subject-first", Username: "test-operator-first"})
	second.logIn(t, "b", authtest.Identity{Subject: "test-subject-second", Username: "test-operator-second"})
	firstStream := first.watchDispatches(t, "a", "first")
	secondStream := second.watchDispatches(t, "a", "second")

	// Logging out on the other replica ends that login's stream and cancels its upstream only.
	second.logOut(t, "b")
	expectCanceled(t, "second", secondStream)
	channeltest.ClosedWithin(t, 5*time.Second, f.dispatcher.streamEnded("second"), "second upstream cancellation")
	first.request(t, "a", http.MethodGet, "/auth/me", http.StatusOK)
	select {
	case <-f.dispatcher.streamEnded("first"):
		t.Fatal("another login's logout canceled the first stream")
	default:
	}

	first.logOut(t, "b")
	expectCanceled(t, "first", firstStream)
	channeltest.ClosedWithin(t, 5*time.Second, f.dispatcher.streamEnded("first"), "first upstream cancellation")
}

func TestDispatcherStreamEndsWhenItsBrowserLoginExpires(t *testing.T) {
	f := newLoginFixture(t)
	browser := f.browser(t)
	const username = "test-operator-expiring"
	browser.logIn(t, "a", authtest.Identity{Subject: "test-subject-expiring", Username: username})
	stream := browser.watchDispatches(t, "a", "expiring")
	if _, err := f.db.ExecContext(t.Context(), `UPDATE operator_browser_session SET expires_at = now() - interval '1 second' WHERE operator_username = $1`, username); err != nil {
		t.Fatal(err)
	}
	if _, err := f.db.ExecContext(t.Context(), `SELECT pg_notify($1, '')`, session.SessionUpdatesChannel); err != nil {
		t.Fatal(err)
	}
	expectCanceled(t, "expiring", stream)
	channeltest.ClosedWithin(t, 5*time.Second, f.dispatcher.streamEnded("expiring"), "expired upstream cancellation")
}

func callApp[Req, Res any](t *testing.T, client *http.Client, base, procedure string, request *Req) (*Res, error) {
	t.Helper()
	response, err := connect.NewClient[Req, Res](client, base+"/upstream/app"+procedure).CallUnary(t.Context(), connect.NewRequest(request))
	if err != nil {
		return nil, err
	}
	return response.Msg, nil
}

func mustCallApp[Req, Res any](t *testing.T, client *http.Client, base, procedure string, request *Req) *Res {
	t.Helper()
	response, err := callApp[Req, Res](t, client, base, procedure, request)
	if err != nil {
		t.Fatalf("%s: %v", procedure, err)
	}
	return response
}

func refusedAs[Res any](t *testing.T, code connect.Code) func(*Res, error) {
	t.Helper()
	return func(response *Res, err error) {
		t.Helper()
		if connect.CodeOf(err) != code {
			t.Fatalf("got %v, %v; want %v", response, err, code)
		}
	}
}

func sessionAttachment(id string) *apppb.DraftAttachment {
	return &apppb.DraftAttachment{Target: &apppb.DraftAttachment_SessionId{SessionId: id}}
}

func authoredAttachment(id string) *apppb.DraftAttachment {
	return &apppb.DraftAttachment{Target: &apppb.DraftAttachment_AuthoredThreadId{AuthoredThreadId: id}}
}

const loginDraftRevision = "11111111-1111-8111-8111-111100000001"

func TestDraftPresenceListsOnlySessionsTheDispatcherHolds(t *testing.T) {
	f := newLoginFixture(t)
	browser := f.browser(t)
	browser.logIn(t, "a", authtest.Identity{Subject: "test-subject", Username: "test-operator"})
	client := browser.on("a")
	presence := func() (*apppb.ListDraftPresenceResponse, error) {
		return callApp[apppb.ListDraftPresenceRequest, apppb.ListDraftPresenceResponse](t, client, f.url, apppb.AppService_ListDraftPresence_FullMethodName, &apppb.ListDraftPresenceRequest{})
	}
	opening, err := presence()
	if err != nil {
		t.Fatal(err)
	}
	account := opening.GetAccountKey()
	visible, hidden := uuid.NewString(), uuid.NewString()
	for _, id := range []string{visible, hidden} {
		f.dispatcher.setSession(id, id)
		listed := mustCallApp[apppb.ListDraftsRequest, apppb.ListDraftsResponse](t, client, f.url, apppb.AppService_ListDrafts_FullMethodName, &apppb.ListDraftsRequest{Attachment: sessionAttachment(id)})
		if listed.GetAccountKey() != account {
			t.Fatalf("Session drafts account %q, presence account %q", listed.GetAccountKey(), account)
		}
		write := &apppb.WriteDraftRequest{Attachment: sessionAttachment(id), AccountKey: account, RevisionId: uuid.NewString(), Text: "test-unsent"}
		// A revision that carries text is a UUIDv8.
		refusedAs[apppb.WriteDraftResponse](t, connect.CodeInvalidArgument)(callApp[apppb.WriteDraftRequest, apppb.WriteDraftResponse](t, client, f.url, apppb.AppService_WriteDraft_FullMethodName, write))
		write.RevisionId = loginDraftRevision
		mustCallApp[apppb.WriteDraftRequest, apppb.WriteDraftResponse](t, client, f.url, apppb.AppService_WriteDraft_FullMethodName, write)
	}
	assertSessions := func(want ...string) {
		t.Helper()
		listed, err := presence()
		if err != nil {
			t.Fatal(err)
		}
		got := slices.Sorted(slices.Values(listed.GetSessionIds()))
		if slices.Sort(want); !slices.Equal(got, want) {
			t.Fatalf("draft presence Sessions %v, want %v", got, want)
		}
	}
	assertSessions(visible, hidden)
	f.dispatcher.forgetSession(hidden)
	assertSessions(visible)
	// A Dispatcher that answers with another Session fails the listing instead of hiding a draft.
	f.dispatcher.setSession(hidden, visible)
	refusedAs[apppb.ListDraftPresenceResponse](t, connect.CodeUnavailable)(presence())
}

func TestAuthoredDraftsNeedNoSessionAndStayApartFromSessionDrafts(t *testing.T) {
	f := newLoginFixture(t)
	browser := f.browser(t)
	browser.logIn(t, "a", authtest.Identity{Subject: "test-subject", Username: "test-operator"})
	client := browser.on("a")
	write := func(request *apppb.WriteDraftRequest) (*apppb.WriteDraftResponse, error) {
		return callApp[apppb.WriteDraftRequest, apppb.WriteDraftResponse](t, client, f.url, apppb.AppService_WriteDraft_FullMethodName, request)
	}
	list := func(attachment *apppb.DraftAttachment) []string {
		t.Helper()
		listed := mustCallApp[apppb.ListDraftsRequest, apppb.ListDraftsResponse](t, client, f.url, apppb.AppService_ListDrafts_FullMethodName, &apppb.ListDraftsRequest{Attachment: attachment})
		var texts []string
		for _, draft := range listed.GetDrafts() {
			texts = append(texts, draft.GetText())
		}
		return texts
	}
	presence := func() *apppb.ListDraftPresenceResponse {
		return mustCallApp[apppb.ListDraftPresenceRequest, apppb.ListDraftPresenceResponse](t, client, f.url, apppb.AppService_ListDraftPresence_FullMethodName, &apppb.ListDraftPresenceRequest{})
	}
	shared := uuid.NewString()
	account := presence().GetAccountKey()
	authored := &apppb.WriteDraftRequest{Attachment: authoredAttachment(shared), AccountKey: "test-other-account", RevisionId: loginDraftRevision, Text: "test-private"}
	refusedAs[apppb.WriteDraftResponse](t, connect.CodePermissionDenied)(write(authored))
	refusedAs[apppb.ListDraftsResponse](t, connect.CodeInvalidArgument)(callApp[apppb.ListDraftsRequest, apppb.ListDraftsResponse](t, client, f.url, apppb.AppService_ListDrafts_FullMethodName, &apppb.ListDraftsRequest{}))
	refusedAs[apppb.WriteDraftResponse](t, connect.CodeInvalidArgument)(write(&apppb.WriteDraftRequest{Attachment: &apppb.DraftAttachment{}, AccountKey: account, RevisionId: loginDraftRevision, Text: "test-private"}))

	// No Dispatcher Session has this ID yet.
	authored.AccountKey = account
	if _, err := write(authored); err != nil {
		t.Fatal(err)
	}
	if got := presence(); !slices.Equal(got.GetAuthoredThreadIds(), []string{shared}) || len(got.GetSessionIds()) != 0 {
		t.Fatalf("presence after the authored draft: %v", got)
	}

	// A Session draft with the same target and revision IDs is a separate draft.
	f.dispatcher.setSession(shared, shared)
	sessionDraft := &apppb.WriteDraftRequest{Attachment: sessionAttachment(shared), AccountKey: account, RevisionId: loginDraftRevision, Text: "test-session-only"}
	if _, err := write(sessionDraft); err != nil {
		t.Fatal(err)
	}
	if got := presence(); !slices.Equal(got.GetSessionIds(), []string{shared}) || !slices.Equal(got.GetAuthoredThreadIds(), []string{shared}) {
		t.Fatalf("presence with both drafts: %v", got)
	}
	retire := &apppb.WriteDraftRequest{Attachment: sessionAttachment(shared), AccountKey: account, BaseRevisionId: loginDraftRevision, RevisionId: uuid.NewString()}
	if _, err := write(retire); err != nil {
		t.Fatal(err)
	}
	if got := list(sessionAttachment(shared)); len(got) != 0 {
		t.Fatalf("retired Session drafts: %v", got)
	}
	if got := presence(); len(got.GetSessionIds()) != 0 || !slices.Equal(got.GetAuthoredThreadIds(), []string{shared}) {
		t.Fatalf("presence after retiring the Session draft: %v", got)
	}
	if got := list(authoredAttachment(shared)); !slices.Equal(got, []string{"test-private"}) {
		t.Fatalf("authored drafts after retiring the Session draft: %v", got)
	}
}

func TestNoticeAcknowledgementsFollowTheOperatorAcrossLoginsAndReplicas(t *testing.T) {
	f := newLoginFixture(t)
	sessionID, otherID := uuid.NewString(), uuid.NewString()
	f.dispatcher.setSession(sessionID, sessionID)
	f.dispatcher.setSession(otherID, otherID)
	operator := authtest.Identity{Subject: "test-subject", Username: "test-operator"}
	first, again, stranger := f.browser(t), f.browser(t), f.browser(t)
	first.logIn(t, "a", operator)
	again.logIn(t, "b", operator)
	stranger.logIn(t, "b", authtest.Identity{Subject: "test-subject-stranger", Username: "test-operator"})

	receipt := func(version int64) *apppb.CommandNoticeRevision {
		return &apppb.CommandNoticeRevision{CommandId: "test-command", ReceiptVersion: proto.Int64(version)}
	}
	outcome := func(cursor int64) *apppb.CommandNoticeRevision {
		return &apppb.CommandNoticeRevision{CommandId: "test-command", OutcomeCursor: proto.Int64(cursor)}
	}
	acknowledge := func(b *loginBrowser, replica string, notice *apppb.CommandNoticeRevision) {
		t.Helper()
		mustCallApp[apppb.AcknowledgeCommandNoticeRequest, apppb.AcknowledgeCommandNoticeResponse](t, b.on(replica), f.url, apppb.AppService_AcknowledgeCommandNotice_FullMethodName,
			&apppb.AcknowledgeCommandNoticeRequest{SessionId: sessionID, Notice: notice})
	}
	lookup := func(b *loginBrowser, notices ...*apppb.CommandNoticeRevision) (*apppb.BatchGetCommandNoticeAcknowledgementsResponse, error) {
		return callApp[apppb.BatchGetCommandNoticeAcknowledgementsRequest, apppb.BatchGetCommandNoticeAcknowledgementsResponse](t, b.on("b"), f.url, apppb.AppService_BatchGetCommandNoticeAcknowledgements_FullMethodName,
			&apppb.BatchGetCommandNoticeAcknowledgementsRequest{SessionId: sessionID, Notices: notices})
	}
	page := func(b *loginBrowser, replica string, request *apppb.ListCommandNoticeAcknowledgementsRequest) (*apppb.ListCommandNoticeAcknowledgementsResponse, error) {
		return callApp[apppb.ListCommandNoticeAcknowledgementsRequest, apppb.ListCommandNoticeAcknowledgementsResponse](t, b.on(replica), f.url, apppb.AppService_ListCommandNoticeAcknowledgements_FullMethodName, request)
	}
	notices := func(acknowledgements []*apppb.CommandNoticeAcknowledgement) []*apppb.CommandNoticeRevision {
		var result []*apppb.CommandNoticeRevision
		for _, acknowledgement := range acknowledgements {
			result = append(result, acknowledgement.GetNotice())
		}
		return result
	}
	assertNotices := func(step string, got []*apppb.CommandNoticeAcknowledgement, want ...*apppb.CommandNoticeRevision) {
		t.Helper()
		if !slices.EqualFunc(notices(got), want, func(a, b *apppb.CommandNoticeRevision) bool { return proto.Equal(a, b) }) {
			t.Fatalf("%s: got %v, want %v", step, notices(got), want)
		}
	}

	acknowledge(first, "a", receipt(1))
	acknowledge(first, "a", outcome(1))
	found, err := lookup(again, receipt(1), receipt(2))
	if err != nil {
		t.Fatal(err)
	}
	assertNotices("another login of the operator", found.GetAcknowledgements(), receipt(1))
	found, err = lookup(stranger, receipt(1), receipt(2), outcome(1))
	if err != nil {
		t.Fatal(err)
	}
	assertNotices("another operator", found.GetAcknowledgements())

	// Replica b serves one acknowledgement a page; its token continues on replica a.
	pages := func(executionFailures bool, want ...*apppb.CommandNoticeRevision) string {
		t.Helper()
		capped, err := page(again, "b", &apppb.ListCommandNoticeAcknowledgementsRequest{SessionId: sessionID, ExecutionFailures: executionFailures, PageSize: 100})
		if err != nil {
			t.Fatal(err)
		}
		assertNotices("capped page", capped.GetAcknowledgements(), want[0])
		rest, err := page(first, "a", &apppb.ListCommandNoticeAcknowledgementsRequest{SessionId: sessionID, ExecutionFailures: executionFailures, PageSize: 100, PageToken: capped.GetNextPageToken()})
		if err != nil || rest.NextPageToken != nil {
			t.Fatalf("second page: %v, %v", rest, err)
		}
		assertNotices("second page", rest.GetAcknowledgements(), want[1:]...)
		return capped.GetNextPageToken()
	}
	acknowledge(again, "b", outcome(2))
	executionToken := pages(true, outcome(2), outcome(1))
	acknowledge(again, "b", receipt(2))
	deliveryToken := pages(false, receipt(2), receipt(1))

	// A token belongs to its listing, Session and operator.
	for name, tc := range map[string]struct {
		browser *loginBrowser
		request *apppb.ListCommandNoticeAcknowledgementsRequest
	}{
		"execution token, delivery listing": {again, &apppb.ListCommandNoticeAcknowledgementsRequest{SessionId: sessionID, PageToken: executionToken}},
		"delivery token, execution listing": {again, &apppb.ListCommandNoticeAcknowledgementsRequest{SessionId: sessionID, ExecutionFailures: true, PageToken: deliveryToken}},
		"another Session":                   {again, &apppb.ListCommandNoticeAcknowledgementsRequest{SessionId: otherID, ExecutionFailures: true, PageToken: executionToken}},
		"another operator":                  {stranger, &apppb.ListCommandNoticeAcknowledgementsRequest{SessionId: sessionID, ExecutionFailures: true, PageToken: executionToken}},
		"oversized page":                    {again, &apppb.ListCommandNoticeAcknowledgementsRequest{SessionId: sessionID, PageSize: 101}},
	} {
		if _, err := page(tc.browser, "b", tc.request); connect.CodeOf(err) != connect.CodeInvalidArgument {
			t.Errorf("%s: %v, want InvalidArgument", name, err)
		}
	}
	both := receipt(1)
	both.OutcomeCursor = proto.Int64(1)
	for name, batch := range map[string][]*apppb.CommandNoticeRevision{
		"no notices":          nil,
		"too many notices":    slices.Repeat([]*apppb.CommandNoticeRevision{receipt(2)}, 101),
		"no revision":         {{CommandId: "test-command"}},
		"receipt and outcome": {both},
	} {
		if _, err := lookup(again, batch...); connect.CodeOf(err) != connect.CodeInvalidArgument {
			t.Errorf("%s: %v, want InvalidArgument", name, err)
		}
	}
}
