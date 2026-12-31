package rpc

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"maps"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/policy/client/reader"
	"github.com/agentydragon/ducktape/agentplane/policy/client/sessionaccess"
	testwakeups "github.com/agentydragon/ducktape/agentplane/testing/wakeups"

	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"

	historypb "github.com/agentydragon/ducktape/agentplane/history_service/api/history_servicepb"
	"github.com/agentydragon/ducktape/agentplane/history_service/internal/projection"
	"github.com/agentydragon/ducktape/agentplane/history_service/internal/reads"
	"github.com/agentydragon/ducktape/agentplane/history_service/internal/storage"
	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	policyservice "github.com/agentydragon/ducktape/agentplane/policy/testing/policyservice"
	"github.com/agentydragon/ducktape/agentplane/postgres/wakeups"
	delegationpb "github.com/agentydragon/ducktape/agentplane/proto/delegation"
	eventpb "github.com/agentydragon/ducktape/agentplane/proto/event"
	eventlogpb "github.com/agentydragon/ducktape/agentplane/proto/event_log"
	"github.com/agentydragon/ducktape/agentplane/testing/grpcmethods"
	"github.com/agentydragon/ducktape/agentplane/testing/kubeapiserver"
	"github.com/agentydragon/ducktape/agentplane/testing/postgres"
	"github.com/google/uuid"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
)

const (
	testAudience        = "test-history-service"
	testNamespace       = "test-reader-namespace"
	testPolicyNamespace = "test-history-policies"
	// callDeadline only bounds a call that stopped making progress, so a hang fails the test.
	callDeadline = 30 * time.Second
)

var (
	kube        *kubeapiserver.Server
	readerToken string
)

func useAPIServer(server *kubeapiserver.Server) (err error) {
	kube = server
	ctx := context.Background()
	if readerToken, err = server.WorkloadToken(ctx, auth.Account{Namespace: testNamespace, Name: "test-reader"}, testAudience); err != nil {
		return err
	}
	return nil
}

var (
	testWriter      = storage.ServiceWriter{SPIFFEID: "spiffe://agentplane/test-history-writer"}
	testEnvironment = storage.Environment{UID: "test-writer-environment-uid"}
)

type testServer struct {
	service *Service
	hub     *wakeups.Hub
	client  historypb.HistoryServiceClient
	history *storage.Store
	db      *sql.DB
}

func newServer(t *testing.T, lease time.Duration) testServer {
	t.Helper()
	return newServerTimingOut(t, lease, callDeadline)
}

// newTestPolicy serves PolicyService for the Identities of testPolicyNamespace.
func newTestPolicy(t *testing.T) *policyservice.Fixture {
	t.Helper()
	return policyservice.New(t, testPolicyNamespace, peertls.SessionsURI)
}

// newSVIDResolver admits the workload callers of the test API server, with Identities resolved through policy.
func newSVIDResolver(t *testing.T, policy *policyservice.Fixture) *auth.SVIDResolver {
	t.Helper()
	return policy.SVIDResolver(t, []string{testNamespace}, policy.View())
}

// newServerTimingOut serves the API to the app as a direct service reader.
func newServerTimingOut(t *testing.T, lease, requestTimeout time.Duration) testServer {
	t.Helper()
	server, connect := newServiceAccessServer(t, lease, requestTimeout, []string{peertls.AppURI}, nil, nil)
	server.client = connect(t, peertls.AppURI)
	return server
}

// newServiceAccessServer serves the API over the shared database with a hub listening to the channels the watch
// follows. The app may connect whether or not it is among directCallers.
// The page budgets staging deploys.
var testFollowLimits = storage.FollowLimits{Entries: 128, Settlements: 128, MaxBytes: 1 << 20}

func newServiceAccessServer(
	t *testing.T,
	lease, requestTimeout time.Duration,
	directCallers []string,
	serviceDelegators []auth.ServiceDelegator,
	identities auth.IdentityUIDReader,
	admin ...func(reader.Identity) bool,
) (testServer, func(*testing.T, string) historypb.HistoryServiceClient) {
	t.Helper()
	db := postgres.Open(t, integrationDatabase.URL)
	hub := testwakeups.NewHub(t, integrationDatabase.URL, storage.ChannelHistory, projection.ChannelSummaries, storage.ChannelSessions)
	history := storage.NewStore(db, storage.Options{FollowLimits: testFollowLimits, SettleDeltas: true})
	var actionAdmin func(reader.Identity) bool
	if len(admin) != 0 {
		actionAdmin = admin[0]
	}
	service := NewService(Options{
		ActionAdmin: actionAdmin,
		Reader:      &reads.Reader{DB: db, History: history, NativeFrameReadBatchSize: 200},
		Wakeups:     hub, RequestTimeout: requestTimeout, WatchLease: lease,
	})
	methods, err := Methods(newSVIDResolver(t, newTestPolicy(t))).WithServiceCallers(ReadMethods(), directCallers)
	if err != nil {
		t.Fatal(err)
	}
	if len(serviceDelegators) > 0 {
		if methods, err = methods.WithServiceDelegation(ReadMethods(), serviceDelegators, identities); err != nil {
			t.Fatal(err)
		}
	}
	callerURIs := append([]string{peertls.AppURI}, directCallers...)
	for _, delegator := range serviceDelegators {
		callerURIs = append(callerURIs, delegator.SPIFFEID)
	}
	connection := grpcmethods.ServeTLSWithTimeout(t, requestTimeout, peertls.HistoryIngressURI, methods, func(server *grpc.Server) {
		historypb.RegisterHistoryServiceServer(server, service)
	}, callerURIs...)
	connect := func(t *testing.T, caller string) historypb.HistoryServiceClient {
		t.Helper()
		return historypb.NewHistoryServiceClient(grpcmethods.AsCaller(connection, caller))
	}
	return testServer{service: service, hub: hub, history: history, db: db}, connect
}

// callContext supplies the test's normal call deadline; all admitted calls use the client SVID.
func callContext(t *testing.T) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), callDeadline)
	t.Cleanup(cancel)
	return ctx
}

// record has the Session recorded as a journal writer's first push does, and returns its position.
func (s testServer) record(t *testing.T) (uuid.UUID, uint64) {
	t.Helper()
	sessionID := uuid.New()
	if _, err := s.history.BindServiceWriter(t.Context(), sessionID, testWriter, testEnvironment, nil); err != nil {
		t.Fatal(err)
	}
	var position uint64
	if err := s.db.QueryRowContext(t.Context(), "SELECT recorded_position FROM session_history WHERE id = $1", sessionID).Scan(&position); err != nil {
		t.Fatal(err)
	}
	return sessionID, position
}

func (s testServer) recordAs(t *testing.T, identity *identitypb.Identity) uuid.UUID {
	t.Helper()
	sessionID := uuid.New()
	if _, err := s.history.BindServiceWriter(t.Context(), sessionID, testWriter,
		storage.Environment{UID: uuid.NewString()}, &storage.Identity{UID: identity.GetUid()}); err != nil {
		t.Fatal(err)
	}
	return sessionID
}

func serviceDelegatedIdentity(t *testing.T, identity *identitypb.Identity) context.Context {
	t.Helper()
	return delegatedContext(t, &delegationpb.Delegation{
		EffectiveCaller: &delegationpb.Delegation_Identity{Identity: identity},
		Provenance:      &delegationpb.Delegation_Session{Session: &delegationpb.SessionProvenance{SessionId: uuid.NewString()}},
	})
}

func delegatedContext(t *testing.T, delegation *delegationpb.Delegation) context.Context {
	t.Helper()
	encoded, err := auth.MarshalDelegation(delegation)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), callDeadline)
	t.Cleanup(cancel)
	return metadata.NewOutgoingContext(ctx, metadata.Pairs(auth.DelegationMetadataKey, string(encoded)))
}

func testEntry(cursor uint64) *eventlogpb.EventEntry {
	return &eventlogpb.EventEntry{
		Cursor: cursor,
		Origin: &eventlogpb.EventOrigin{SourceId: "test-runner-journal", Sequence: cursor},
		Event:  &eventpb.Event{Observation: &eventpb.Event_HarnessStderr{HarnessStderr: &eventpb.HarnessStderr{Data: []byte("journal")}}},
	}
}

func TestEveryRPCRequiresAWorkloadSVID(t *testing.T) {
	methods := Methods(newSVIDResolver(t, newTestPolicy(t)))
	register := func(server *grpc.Server) {
		historypb.RegisterHistoryServiceServer(server, historypb.UnimplementedHistoryServiceServer{})
	}
	connection := grpcmethods.Serve(t, methods, register)
	for _, method := range grpcmethods.Of(historypb.HistoryService_ServiceDesc) {
		t.Run(method.Name, func(t *testing.T) {
			for name, ctx := range map[string]context.Context{
				"no credential": t.Context(),
				"bearer only":   metadata.AppendToOutgoingContext(t.Context(), "authorization", "Bearer "+readerToken),
			} {
				if got := status.Code(method.Call(ctx, connection)); got != codes.Unauthenticated {
					t.Errorf("%s: %v, want Unauthenticated", name, got)
				}
			}
			unlisted := maps.Clone(methods)
			delete(unlisted, method.Name)
			if got := status.Code(method.Call(t.Context(), grpcmethods.Serve(t, unlisted, register))); got != codes.PermissionDenied {
				t.Errorf("unlisted method got %v", got)
			}
		})
	}
}

func TestAFailureReachesTheClientAsAFixedStatus(t *testing.T) {
	expired, cancelExpired := context.WithDeadline(t.Context(), time.Now().Add(-time.Second))
	defer cancelExpired()
	canceled, cancel := context.WithCancel(t.Context())
	cancel()
	for name, test := range map[string]struct {
		ctx  context.Context
		err  error
		want codes.Code
	}{
		"unknown Session":          {t.Context(), fmt.Errorf("%w: a Session", storage.ErrNotFound), codes.NotFound},
		"unknown evidence":         {t.Context(), fmt.Errorf("%w: a Session", reads.ErrEvidenceNotFound), codes.NotFound},
		"reset epoch":              {t.Context(), fmt.Errorf("%w: a Session", reads.ErrScopeReset), codes.FailedPrecondition},
		"invalid stored entity":    {t.Context(), fmt.Errorf("%w: a row", reads.ErrInvalidStoredEntity), codes.Internal},
		"invalid request":          {t.Context(), fmt.Errorf("%w: a limit", storage.ErrInvalidArgument), codes.InvalidArgument},
		"oversized history entry":  {t.Context(), fmt.Errorf("%w: cursor 12", storage.ErrEntryTooLarge), codes.ResourceExhausted},
		"answered status":          {t.Context(), status.Error(codes.PermissionDenied, "refused"), codes.PermissionDenied},
		"expired request deadline": {expired, errors.New("query canceled"), codes.DeadlineExceeded},
		"canceled call":            {canceled, errors.New("query canceled"), codes.Canceled},
		"backend failure":          {t.Context(), errors.New("pq: password authentication failed for user secret-user"), codes.Unavailable},
	} {
		t.Run(name, func(t *testing.T) {
			got := status.Convert(failure(test.ctx, test.err))
			if got.Code() != test.want {
				t.Errorf("%v, want %v", got.Code(), test.want)
			}
			if strings.Contains(got.Message(), "secret-user") {
				t.Errorf("the client was told the cause: %q", got.Message())
			}
		})
	}
}

func TestReadSessionObservationsOmitsLargeStderrBody(t *testing.T) {
	server := newServer(t, time.Minute)
	sessionID, _ := server.record(t)
	body := strings.Repeat("x", 1<<20)
	entry := testEntry(1)
	entry.GetEvent().GetHarnessStderr().Data = []byte(body)
	if _, err := server.history.Append(t.Context(), sessionID, []*eventlogpb.EventEntry{entry}); err != nil {
		t.Fatal(err)
	}
	ctx := callContext(t)
	observations, err := server.client.ReadSessionObservations(ctx, &historypb.ReadSessionObservationsRequest{SessionId: sessionID.String(), Limit: 1})
	if err != nil {
		t.Fatal(err)
	}
	got := observations.GetObservations()
	if len(got) != 1 || got[0].GetCursor() != 1 || got[0].GetKind() != historypb.EventKind_EVENT_KIND_HARNESS_STDERR {
		t.Fatalf("observation page does not identify the stderr entry: %v", got)
	}
	if size := proto.Size(observations); size > 128 {
		t.Errorf("observation page is %d bytes; want cursor and kind only", size)
	}

	events, err := server.client.ReadSessionEvents(ctx, &historypb.ReadSessionEventsRequest{
		SessionId: sessionID.String(), Limit: 1, MaxBytes: 2 << 20,
		Select: &historypb.ReadSessionEventsRequest_AfterCursor{AfterCursor: 0},
	})
	if err != nil {
		t.Fatal(err)
	}
	if got := events.GetEntries(); len(got) != 1 || string(got[0].GetEvent().GetHarnessStderr().GetData()) != body {
		t.Fatal("event read did not return the full stderr body")
	}
}

func TestSessionHistoryIsReadOverGRPC(t *testing.T) {
	server := newServer(t, time.Minute)
	sessionID, _ := server.record(t)
	if _, err := server.history.Append(t.Context(), sessionID, []*eventlogpb.EventEntry{testEntry(1), testEntry(2), testEntry(3)}); err != nil {
		t.Fatal(err)
	}
	ctx := callContext(t)

	events, err := server.client.ReadSessionEvents(ctx, &historypb.ReadSessionEventsRequest{SessionId: sessionID.String(), Select: &historypb.ReadSessionEventsRequest_AfterCursor{AfterCursor: 1}, Limit: 1})
	if err != nil {
		t.Fatal(err)
	}
	if len(events.GetEntries()) != 1 || events.GetEntries()[0].GetCursor() != 2 || events.GetLastCursor() != 3 {
		t.Errorf("events after 1 (limit 1): %v", events)
	}
	if _, err := server.db.ExecContext(t.Context(),
		"INSERT INTO session_event_removed_range (session_id, first_cursor, last_cursor) VALUES ($1, 2, 3)", sessionID); err != nil {
		t.Fatal(err)
	}
	observations, err := server.client.ReadSessionObservations(ctx, &historypb.ReadSessionObservationsRequest{SessionId: sessionID.String(), Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	if settled := observations.GetSettled(); len(settled) != 1 || settled[0].GetFirst() != 2 || settled[0].GetLast() != 3 {
		t.Errorf("settled %v, want the range 2 through 3", settled)
	}
	var cursors []uint64
	for _, observation := range observations.GetObservations() {
		cursors = append(cursors, observation.GetCursor())
	}
	if len(cursors) != 3 || cursors[0] != 1 || cursors[2] != 3 {
		t.Errorf("observation cursors %v, want 1 through 3", cursors)
	}
	summaryResponse, err := server.client.GetSessionSummary(ctx, &historypb.GetSessionSummaryRequest{SessionId: sessionID.String()})
	summary := summaryResponse.GetSummary()
	if err != nil {
		t.Fatal(err)
	}
	if summary.GetCommittedCursor() != 3 {
		t.Errorf("summary committed through %d, want 3", summary.GetCommittedCursor())
	}
	unrecorded := uuid.NewString()
	batch, err := server.client.BatchGetSessionSummaries(ctx, &historypb.BatchGetSessionSummariesRequest{SessionIds: []string{sessionID.String(), unrecorded}})
	if err != nil {
		t.Fatal(err)
	}
	if len(batch.GetSummaries()) != 1 || batch.GetSummaries()[0].GetSessionId() != sessionID.String() {
		t.Errorf("batch %v, want only the recorded Session", batch)
	}
	search := &historypb.FindSessionsRequest{EnvironmentUid: testEnvironment.UID, Limit: 20}
	for {
		found, err := server.client.FindSessions(ctx, search)
		if err != nil {
			t.Fatal(err)
		}
		if containsSession(found, sessionID) {
			break
		}
		if found.NextAfterSessionId <= search.AfterSessionId {
			t.Fatalf("Session %s missing from search for %q", sessionID, testEnvironment.UID)
		}
		search.AfterSessionId = found.NextAfterSessionId
	}
}

func containsSession(found *historypb.FindSessionsResponse, sessionID uuid.UUID) bool {
	for _, session := range found.GetSessions() {
		if session.GetSessionId() == sessionID.String() {
			return true
		}
	}
	return false
}

func TestServiceReaderAndDelegatedServiceUseSeparateReadScopes(t *testing.T) {
	owner := &identitypb.Identity{Name: "service-scope-owner-" + uuid.NewString(), Uid: uuid.NewString()}
	other := &identitypb.Identity{Name: "service-scope-other-" + uuid.NewString(), Uid: uuid.NewString()}
	server, connect := newServiceAccessServer(
		t,
		time.Second,
		callDeadline,
		[]string{peertls.GitHubObserverURI},
		[]auth.ServiceDelegator{{SPIFFEID: peertls.ActionsURI}},
		newLiveIdentities(owner, other),
	)
	owned := server.recordAs(t, owner)
	foreign := server.recordAs(t, other)
	unowned, _ := server.record(t)
	for _, sessionID := range []uuid.UUID{owned, foreign, unowned} {
		if _, err := server.history.Append(t.Context(), sessionID, []*eventlogpb.EventEntry{testEntry(1)}); err != nil {
			t.Fatal(err)
		}
	}
	request := func(sessionID uuid.UUID) *historypb.ReadSessionEventsRequest {
		return &historypb.ReadSessionEventsRequest{SessionId: sessionID.String(), Limit: 10}
	}

	// A configured direct service reader has the backend-wide scope, including retained
	// Identity-owned Sessions and Sessions without an execution Identity.
	directReader := connect(t, peertls.GitHubObserverURI)
	for _, sessionID := range []uuid.UUID{owned, foreign, unowned} {
		page, err := directReader.ReadSessionEvents(callContext(t), request(sessionID))
		if err != nil || len(page.GetEntries()) != 1 {
			t.Errorf("allowlisted direct reader of %s = %+v, %v", sessionID, page, err)
		}
	}

	// The delegator has no direct reader grant, and an unrelated service has neither grant.
	for name, actor := range map[string]string{
		"delegator without envelope": peertls.ActionsURI,
		"unlisted service":           peertls.AppURI,
	} {
		t.Run(name, func(t *testing.T) {
			client := connect(t, actor)
			if _, err := client.ReadSessionEvents(callContext(t), request(owned)); status.Code(err) != codes.PermissionDenied {
				t.Fatalf("direct service read = %v, want PermissionDenied", err)
			}
		})
	}

	delegator := connect(t, peertls.ActionsURI)
	delegated := serviceDelegatedIdentity(t, owner)
	page, err := delegator.ReadSessionEvents(delegated, request(owned))
	if err != nil || len(page.GetEntries()) != 1 {
		t.Fatalf("delegated owner read = %+v, %v", page, err)
	}
	for _, sessionID := range []uuid.UUID{foreign, unowned} {
		if _, err := delegator.ReadSessionEvents(delegated, request(sessionID)); status.Code(err) != codes.NotFound {
			t.Errorf("delegated read of other Identity or unowned Session %s = %v, want NotFound", sessionID, err)
		}
	}
}

func TestOnlyAnActionDelegatingAHistoryAdminGetsTheServiceReadScope(t *testing.T) {
	owner := &identitypb.Identity{Name: "test-history-owner", Uid: uuid.NewString()}
	admin := &identitypb.Identity{Name: "test-history-admin", Uid: uuid.NewString()}
	ordinary := &identitypb.Identity{Name: "test-history-caller", Uid: uuid.NewString()}
	var grant atomic.Bool
	grant.Store(true)
	server, connect := newServiceAccessServer(t, time.Minute, callDeadline, []string{peertls.ActionsURI},
		[]auth.ServiceDelegator{{SPIFFEID: peertls.ActionsURI}, {SPIFFEID: peertls.GitHubObserverURI}},
		newLiveIdentities(owner, admin, ordinary), func(caller reader.Identity) bool { return caller.UID == admin.Uid && grant.Load() })
	foreign := server.recordAs(t, owner)
	if _, err := server.history.Append(t.Context(), foreign, []*eventlogpb.EventEntry{testEntry(1)}); err != nil {
		t.Fatal(err)
	}
	req := &historypb.ReadSessionEventsRequest{SessionId: foreign.String(), Limit: 10}
	actions := connect(t, peertls.ActionsURI)
	action := &delegationpb.Delegation_Action{Action: &delegationpb.ActionProvenance{RequestId: uuid.NewString(), ExecutionId: uuid.NewString()}}
	ctx := delegatedContext(t, &delegationpb.Delegation{EffectiveCaller: &delegationpb.Delegation_Identity{Identity: admin}, Provenance: action})
	if page, err := actions.ReadSessionEvents(ctx, req); err != nil || len(page.GetEntries()) != 1 {
		t.Fatalf("History admin read = %v, %v", page, err)
	}
	if _, err := actions.ReadSessionEvents(delegatedContext(t, &delegationpb.Delegation{EffectiveCaller: &delegationpb.Delegation_Identity{Identity: ordinary}, Provenance: action}), req); status.Code(err) != codes.NotFound {
		t.Fatalf("ordinary delegated read = %v, want NotFound", err)
	}
	if _, err := connect(t, peertls.GitHubObserverURI).ReadSessionEvents(ctx, req); status.Code(err) != codes.NotFound {
		t.Fatalf("another actor using the same Identity gets History admin scope: %v", err)
	}
	if _, err := actions.ReadSessionEvents(serviceDelegatedIdentity(t, admin), req); status.Code(err) != codes.NotFound {
		t.Fatalf("Session provenance got History admin scope: %v", err)
	}
	grant.Store(false)
	if _, err := actions.ReadSessionEvents(ctx, req); status.Code(err) != codes.NotFound {
		t.Fatalf("revoked History admin read = %v, want NotFound", err)
	}
	if _, err := actions.ReadSessionEvents(callContext(t), req); err != nil {
		t.Fatalf("existing direct read: %v", err)
	}
}

func TestRevokedHistoryGrantStopsFollow(t *testing.T) {
	parent := &identitypb.Identity{Name: "parent", Uid: uuid.NewString()}
	worker := &identitypb.Identity{Name: "worker", Uid: uuid.NewString()}
	server, connect := newServiceAccessServer(t, time.Minute, callDeadline, nil, []auth.ServiceDelegator{{SPIFFEID: peertls.ActionsURI}}, newLiveIdentities(parent, worker))
	id := server.recordAs(t, worker)
	var revoked atomic.Bool
	server.service.access = func(caller reader.Identity) sessionaccess.Scope {
		scope := sessionaccess.Resolve(nil, caller)
		if caller.UID == parent.GetUid() && !revoked.Load() {
			scope[reader.Identity{UID: worker.GetUid()}] = sessionaccess.Read
		}
		return scope
	}
	client := connect(t, peertls.ActionsURI)
	ctx := serviceDelegatedIdentity(t, parent)
	stream, err := client.FollowSession(ctx, &historypb.FollowSessionRequest{SessionId: id.String(), Start: &historypb.FollowSessionRequest_AfterCursor{AfterCursor: 0}, Follow: true})
	if err != nil {
		t.Fatal(err)
	}
	frame, err := stream.Recv()
	if err != nil || frame.GetCaughtUp() == nil {
		t.Fatalf("opening snapshot: %v, %v", frame, err)
	}
	revoked.Store(true)
	if _, err := server.history.Append(t.Context(), id, []*eventlogpb.EventEntry{testEntry(1)}); err != nil {
		t.Fatal(err)
	}
	if frame, err := stream.Recv(); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("follow after revocation: %v, %v", frame, err)
	}
	if _, err := client.ReadSessionEvents(ctx, &historypb.ReadSessionEventsRequest{SessionId: id.String(), Limit: 1}); status.Code(err) != codes.NotFound {
		t.Fatalf("read after revocation: %v", err)
	}
}

func TestAnUnfoldedOrUnknownSessionReadsAsNotFoundWhereItHasNoHistory(t *testing.T) {
	server := newServer(t, time.Minute)
	ctx := callContext(t)
	sessionID := uuid.NewString()
	entity := &historypb.EntityKey{EntityKind: historypb.SessionViewEntityKind_SESSION_VIEW_ENTITY_KIND_ITEM, EntityId: "test-entity"}
	for name, call := range map[string]func() error{
		"events": func() error {
			_, err := server.client.ReadSessionEvents(ctx, &historypb.ReadSessionEventsRequest{SessionId: sessionID, Limit: 10})
			return err
		},
		"summary": func() error {
			_, err := server.client.GetSessionSummary(ctx, &historypb.GetSessionSummaryRequest{SessionId: sessionID})
			return err
		},
		"evidence": func() error {
			_, err := server.client.ReadEntityEvidence(ctx, &historypb.ReadEntityEvidenceRequest{SessionId: sessionID, ProjectionEpoch: "test-epoch", Entity: entity, Limit: 10})
			return err
		},
		"native frames": func() error {
			_, err := server.client.ReadNativeFrames(ctx, &historypb.ReadNativeFramesRequest{SessionId: sessionID, ProjectionEpoch: "test-epoch", Entity: entity, ObservationCursor: 1, Limit: 10})
			return err
		},
	} {
		t.Run(name, func(t *testing.T) {
			if got := status.Code(call()); got != codes.NotFound {
				t.Errorf("%v, want NotFound", got)
			}
		})
	}
	_, err := server.client.GetSessionSummary(ctx, &historypb.GetSessionSummaryRequest{SessionId: "not-a-uuid"})
	if got := status.Code(err); got != codes.InvalidArgument {
		t.Errorf("a malformed Session ID: %v, want InvalidArgument", got)
	}
}

func TestACallThatOutlastsTheRequestTimeoutIsAbandoned(t *testing.T) {
	server := newServerTimingOut(t, time.Hour, time.Nanosecond)
	sessionID, _ := server.record(t)
	_, err := server.client.GetSessionSummary(callContext(t), &historypb.GetSessionSummaryRequest{SessionId: sessionID.String()})
	if got := status.Code(err); got != codes.DeadlineExceeded {
		t.Errorf("%v, want DeadlineExceeded", got)
	}
}

type liveIdentities struct {
	uids map[string]string
}

func newLiveIdentities(identities ...*identitypb.Identity) *liveIdentities {
	live := &liveIdentities{uids: make(map[string]string)}
	for _, identity := range identities {
		live.uids[identity.GetName()] = identity.GetUid()
	}
	return live
}

func (live *liveIdentities) GetIdentityUID(_ context.Context, name string) (string, bool, error) {
	uid, found := live.uids[name]
	return uid, found, nil
}

func (live *liveIdentities) GetIdentityName(_ context.Context, uid string) (string, bool, error) {
	for name, current := range live.uids {
		if current == uid {
			return name, true, nil
		}
	}
	return "", false, nil
}
