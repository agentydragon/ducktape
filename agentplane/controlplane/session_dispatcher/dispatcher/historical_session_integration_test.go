package dispatcher

import (
	"context"
	"errors"
	"maps"
	"testing"
	"time"

	dispatcherpb "github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/api/session_dispatcherpb"
	"github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/internal/store"
	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	sessionpb "github.com/agentydragon/ducktape/agentplane/proto/session"
	"github.com/agentydragon/ducktape/agentplane/testing/grpcmethods"
	"github.com/agentydragon/ducktape/agentplane/testing/postgres"
	"github.com/google/uuid"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"k8s.io/apimachinery/pkg/util/sets"
)

func TestHistoricalSessionLifecycle(t *testing.T) {
	queue, dsn := testStoreWithURL(t, 3)
	service := sessionWatchService(queue, sessionWatchHub(t, dsn, "historical-sessions"))
	service.DispatcherServices = sets.New(peertls.AppURI, peertls.GitHubObserverURI)
	rule, err := auth.Services(service.DispatcherServices.UnsortedList())
	if err != nil {
		t.Fatal(err)
	}
	appOnly, err := auth.Services([]string{peertls.AppURI})
	if err != nil {
		t.Fatal(err)
	}
	methods := Methods(rule)
	maps.Copy(methods, AdmissionMethods(appOnly, appOnly))
	conn := grpcmethods.ServeTLSWithTimeout(t, 0, peertls.SessionDispatcherURI, methods, func(server *grpc.Server) {
		dispatcherpb.RegisterSessionDispatcherServiceServer(server, service)
	}, peertls.AppURI, peertls.GitHubObserverURI)
	app := dispatcherpb.NewSessionDispatcherServiceClient(grpcmethods.AsCaller(conn, peertls.AppURI))
	other := dispatcherpb.NewSessionDispatcherServiceClient(grpcmethods.AsCaller(conn, peertls.GitHubObserverURI))
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	id := "00000000-0000-4000-8000-000000000001"
	archive := &dispatcherpb.ArchiveHistoricalSessionRequest{SessionId: id}
	unarchive := &dispatcherpb.UnarchiveHistoricalSessionRequest{SessionId: id}

	if _, err := app.ArchiveHistoricalSession(ctx, &dispatcherpb.ArchiveHistoricalSessionRequest{SessionId: "invalid"}); status.Code(err) != codes.InvalidArgument {
		t.Fatalf("noncanonical ID: %v", err)
	}
	if _, err := app.UnarchiveHistoricalSession(ctx, unarchive); status.Code(err) != codes.NotFound {
		t.Fatalf("unarchive missing Session: %v", err)
	}
	if _, err := other.ArchiveHistoricalSession(ctx, archive); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("other service archive: %v", err)
	}
	if _, err := other.ListHistoricalSessions(ctx, &dispatcherpb.ListHistoricalSessionsRequest{}); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("other service list: %v", err)
	}
	archived, err := app.ArchiveHistoricalSession(ctx, archive)
	if err != nil || archived.GetSession().GetSessionId() != id || !archived.GetSession().GetArchived() {
		t.Fatalf("initial archive: %v, %v", archived, err)
	}
	watch, err := app.WatchHistoricalSessions(ctx, &dispatcherpb.WatchHistoricalSessionsRequest{})
	if err != nil {
		t.Fatal(err)
	}
	initial, err := watch.Recv()
	if err != nil || initial.GetSession().GetSessionId() != id || !initial.GetSession().GetArchived() {
		t.Fatalf("initial frame: %v, %v", initial, err)
	}
	caughtUp, err := watch.Recv()
	if err != nil || caughtUp.GetCaughtUp() == nil || caughtUp.GetResumeToken() == "" {
		t.Fatalf("initial checkpoint: %v, %v", caughtUp, err)
	}
	if _, err := app.ArchiveHistoricalSession(ctx, archive); err != nil {
		t.Fatal(err)
	}
	unarchived, err := app.UnarchiveHistoricalSession(ctx, unarchive)
	if err != nil || unarchived.GetSession().GetSessionId() != id || unarchived.GetSession().GetArchived() {
		t.Fatalf("unarchive: %v, %v", unarchived, err)
	}
	update, err := watch.Recv()
	if err != nil || update.GetSession().GetSessionId() != id || update.GetSession().GetArchived() || update.GetResumeToken() == caughtUp.GetResumeToken() {
		t.Fatalf("unarchive watch update: %v, %v", update, err)
	}
	if _, err := app.UnarchiveHistoricalSession(ctx, unarchive); err != nil {
		t.Fatal(err)
	}
	resumed, err := app.WatchHistoricalSessions(ctx, &dispatcherpb.WatchHistoricalSessionsRequest{ResumeToken: update.GetResumeToken()})
	if err != nil {
		t.Fatal(err)
	}
	checkpoint, err := resumed.Recv()
	if err != nil || checkpoint.GetCaughtUp() == nil || checkpoint.GetResumeToken() != update.GetResumeToken() {
		t.Fatalf("no-op unarchive advanced checkpoint: %v, %v", checkpoint, err)
	}
	if got := postgres.Count(t, queue.DB, "SELECT version FROM historical_session_watch_version WHERE singleton"); got != 2 {
		t.Fatalf("two distinct archive decisions advanced the version to %d", got)
	}

	second := "00000000-0000-4000-8000-000000000002"
	if _, err := app.ArchiveHistoricalSession(ctx, &dispatcherpb.ArchiveHistoricalSessionRequest{SessionId: second}); err != nil {
		t.Fatal(err)
	}
	firstPage, err := app.ListHistoricalSessions(ctx, &dispatcherpb.ListHistoricalSessionsRequest{Limit: 1})
	if err != nil || len(firstPage.GetSessions()) != 1 || firstPage.Sessions[0].GetSessionId() != id || firstPage.Sessions[0].GetArchived() || firstPage.GetNextPageToken() == "" {
		t.Fatalf("unarchived Session on first page: %v, %v", firstPage, err)
	}
	nextPage, err := app.ListHistoricalSessions(ctx, &dispatcherpb.ListHistoricalSessionsRequest{Limit: 1, PageToken: firstPage.NextPageToken})
	if err != nil || len(nextPage.GetSessions()) != 1 || nextPage.Sessions[0].GetSessionId() != second || nextPage.NextPageToken != "" {
		t.Fatalf("second page: %v, %v", nextPage, err)
	}

	if _, err := app.GetSession(ctx, &dispatcherpb.GetSessionRequest{SessionId: id}); status.Code(err) != codes.NotFound {
		t.Fatalf("get Session for unarchived Session: %v", err)
	}
	if _, err := app.ReopenSession(ctx, &dispatcherpb.ReopenSessionRequest{SessionId: id}); status.Code(err) != codes.NotFound {
		t.Fatalf("reopen historical Session: %v", err)
	}
	if _, err := app.SubmitInput(ctx, &dispatcherpb.SubmitInputRequest{SessionId: id, CommandId: uuid.NewString(), Text: "hello"}); status.Code(err) != codes.NotFound {
		t.Fatalf("submit input to historical Session: %v", err)
	}
	if _, err := createSession(queue, ctx, id, "test-environment", environmentUID, &sessionpb.SessionSpec{}, nil); !errors.Is(err, store.ErrSessionIDInUse) {
		t.Fatalf("open Session over unarchived Session: %v", err)
	}
	list, err := app.ListSessions(ctx, &dispatcherpb.ListSessionsRequest{})
	if err != nil || len(list.GetSessions()) != 0 {
		t.Fatalf("Session list: %v, %v", list, err)
	}
	rearchived, err := app.ArchiveHistoricalSession(ctx, archive)
	if err != nil || !rearchived.GetSession().GetArchived() {
		t.Fatalf("rearchive: %v, %v", rearchived, err)
	}
}

// Hold CreateSession under its Session lock, then start a historical import on another connection.
// An import after the Session commits must see its reservation and leave no catalog record.
func TestHistoricalSessionImportRacesSessionCreation(t *testing.T) {
	queue, dsn := testStoreWithURL(t, 3)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	queue.DB.SetMaxOpenConns(1)
	sessionPID := postgres.BackendPID(t, ctx, queue.DB)
	importDB := postgres.Open(t, dsn)
	importDB.SetMaxOpenConns(1)
	importPID := postgres.BackendPID(t, ctx, importDB)
	importer := store.NewIsolatedStoreForTest(importDB, 3)
	id := uuid.NewString()
	locked := make(chan struct{})
	release := make(chan struct{})
	created := make(chan error, 1)
	go func() {
		spec := &sessionpb.SessionSpec{}
		_, err := queue.CreateSessionWithAdmissionCheck(ctx, id, "test-environment", environmentUID, testPlacement(spec, environmentUID), spec, nil,
			store.SessionExecution{Identity: testExecutionIdentity()}, testStoreCaller(), func(ctx context.Context) error {
				close(locked)
				select {
				case <-release:
					return nil
				case <-ctx.Done():
					return ctx.Err()
				}
			})
		created <- err
	}()
	select {
	case <-locked:
	case err := <-created:
		t.Fatalf("create before admission: %v", err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	imported := make(chan error, 1)
	go func() {
		_, err := importer.SetHistoricalSessionArchived(ctx, id, true)
		imported <- err
	}()
	observer := postgres.Open(t, dsn)
	postgres.WaitForBlocker(t, ctx, observer, importPID, sessionPID)
	close(release)
	if err := <-created; err != nil {
		t.Fatal(err)
	}
	if err := <-imported; !errors.Is(err, store.ErrSessionIDInUse) {
		t.Fatalf("historical import over concurrently created Session: %v", err)
	}
	if got := postgres.Count(t, observer, "SELECT count(*) FROM historical_session"); got != 0 {
		t.Fatalf("lost exclusion: %d historical rows", got)
	}
}
