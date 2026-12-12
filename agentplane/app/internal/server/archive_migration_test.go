package server

import (
	"bytes"
	"context"
	"errors"
	"os"
	"testing"

	"github.com/agentydragon/ducktape/agentplane/app/internal/migrations"
	sessionpb "github.com/agentydragon/ducktape/agentplane/proto/session"
	dispatcherpb "github.com/agentydragon/ducktape/agentplane/session_dispatcher/dispatcher/api/session/session_dispatcherpb"
	"github.com/agentydragon/ducktape/agentplane/testing/postgres"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

var archiveDatabase *postgres.Database

func TestMain(m *testing.M) {
	os.Exit(postgres.RunIntegrationTests(m.Run, migrations.Up, &archiveDatabase))
}

type migrationDispatcher struct {
	sessions   map[string]*dispatcherpb.Session
	historical map[string]*dispatcherpb.HistoricalThread
	fail       string
	calls      []string
}

func (f *migrationDispatcher) GetSession(_ context.Context, request *dispatcherpb.GetSessionRequest) (*dispatcherpb.GetSessionResponse, error) {
	if session := f.sessions[request.GetSessionId()]; session != nil {
		return &dispatcherpb.GetSessionResponse{Session: session}, nil
	}
	return nil, status.Error(codes.NotFound, "Session not found")
}

func (f *migrationDispatcher) ListSessions(_ context.Context, _ *dispatcherpb.ListSessionsRequest) (*dispatcherpb.ListSessionsResponse, error) {
	result := &dispatcherpb.ListSessionsResponse{}
	for _, session := range f.sessions {
		result.Sessions = append(result.Sessions, session)
	}
	return result, nil
}

func (f *migrationDispatcher) ArchiveSession(_ context.Context, request *dispatcherpb.ArchiveSessionRequest) (*dispatcherpb.ArchiveSessionResponse, error) {
	id := request.GetSessionId()
	f.calls = append(f.calls, id)
	if id == f.fail {
		return nil, errors.New("injected failure")
	}
	session := f.sessions[id]
	session.Status.Archived = true
	return &dispatcherpb.ArchiveSessionResponse{Session: session}, nil
}

func (f *migrationDispatcher) ListHistoricalThreads(_ context.Context, _ *dispatcherpb.ListHistoricalThreadsRequest) (*dispatcherpb.ListHistoricalThreadsResponse, error) {
	result := &dispatcherpb.ListHistoricalThreadsResponse{}
	for _, thread := range f.historical {
		result.Threads = append(result.Threads, thread)
	}
	return result, nil
}

func (f *migrationDispatcher) ArchiveHistoricalThread(_ context.Context, request *dispatcherpb.ArchiveHistoricalThreadRequest) (*dispatcherpb.ArchiveHistoricalThreadResponse, error) {
	id := request.GetSessionId()
	f.calls = append(f.calls, id)
	if id == f.fail {
		return nil, errors.New("injected failure")
	}
	if f.sessions[id] != nil {
		return nil, status.Error(codes.AlreadyExists, "a Session exists")
	}
	if f.historical == nil {
		f.historical = map[string]*dispatcherpb.HistoricalThread{}
	}
	thread := &dispatcherpb.HistoricalThread{SessionId: id, Archived: true}
	f.historical[id] = thread
	return &dispatcherpb.ArchiveHistoricalThreadResponse{Thread: thread}, nil
}

func migrationClosed(id string) *dispatcherpb.Session {
	return &dispatcherpb.Session{SessionId: id, Status: &dispatcherpb.SessionStatus{
		Admission: dispatcherpb.SessionStatus_ADMISSION_CLOSED,
		Activity: &dispatcherpb.SessionActivity{Kind: &dispatcherpb.SessionActivity_EnvironmentDown_{
			EnvironmentDown: &dispatcherpb.SessionActivity_EnvironmentDown{Cause: dispatcherpb.SessionActivity_EnvironmentDown_SUSPENDED},
		}},
	}}
}

func TestArchiveMigrationPlansThenRetriesPartialApply(t *testing.T) {
	ctx := t.Context()
	db := postgres.Open(t, archiveDatabase.Clone(t))
	const first = "10000000-0000-4000-8000-000000000001"
	const second = "10000000-0000-4000-8000-000000000002"
	if _, err := db.ExecContext(ctx, "INSERT INTO thread (id, created_at, archived) VALUES ($1,now(),true),($2,now(),true)", first, second); err != nil {
		t.Fatal(err)
	}
	fake := &migrationDispatcher{sessions: map[string]*dispatcherpb.Session{first: migrationClosed(first)}}
	var output bytes.Buffer
	if err := migrateArchivedSessions(ctx, db, fake, false, "", &output); err != nil || !bytes.Contains(output.Bytes(), []byte(`"historical":true`)) || len(fake.calls) != 0 {
		t.Fatalf("plan: output %s calls %v error %v", &output, fake.calls, err)
	}
	fake.sessions[second] = migrationClosed(second)
	fake.fail = second
	if err := migrateArchivedSessions(ctx, db, fake, true, "", &output); err == nil || !fake.sessions[first].Status.Archived {
		t.Fatalf("expected recoverable partial import: %v", err)
	}
	fake.fail = ""
	if err := migrateArchivedSessions(ctx, db, fake, true, "", &output); err != nil || !fake.sessions[second].Status.Archived {
		t.Fatalf("retry: %v", err)
	}
	var retained int
	if err := db.QueryRowContext(ctx, "SELECT count(*) FROM thread WHERE archived").Scan(&retained); err != nil || retained != 2 {
		t.Fatalf("App metadata changed: %d %v", retained, err)
	}
}

func TestArchiveMigrationRefusesOpenAndUnexpectedArchivedSessions(t *testing.T) {
	ctx := t.Context()
	db := postgres.Open(t, archiveDatabase.Clone(t))
	const id = "10000000-0000-4000-8000-000000000001"
	if _, err := db.ExecContext(ctx, "INSERT INTO thread (id, created_at, archived) VALUES ($1,now(),true)", id); err != nil {
		t.Fatal(err)
	}
	open := migrationClosed(id)
	open.Status.Admission = dispatcherpb.SessionStatus_ADMISSION_OPEN
	fake := &migrationDispatcher{sessions: map[string]*dispatcherpb.Session{id: open}}
	var output bytes.Buffer
	if err := migrateArchivedSessions(ctx, db, fake, true, "", &output); err == nil || len(fake.calls) != 0 {
		t.Fatalf("open Session allowed import: %v %v", fake.calls, err)
	}
	open.Status.Admission = dispatcherpb.SessionStatus_ADMISSION_CLOSED
	extra := migrationClosed("extra")
	extra.Status.Archived = true
	fake.sessions["extra"] = extra
	if err := migrateArchivedSessions(ctx, db, fake, true, "", &output); err == nil || len(fake.calls) != 0 {
		t.Fatalf("unexpected archive allowed import: %v %v", fake.calls, err)
	}
}

func TestArchiveMigrationReviewedAbsentCentralSession(t *testing.T) {
	ctx := t.Context()
	db := postgres.Open(t, archiveDatabase.Clone(t))
	const id = "10000000-0000-4000-8000-000000000001"
	if _, err := db.ExecContext(ctx, "INSERT INTO thread (id, created_at, archived) VALUES ($1,now(),true)", id); err != nil {
		t.Fatal(err)
	}
	session := &dispatcherpb.Session{
		SessionId: id,
		Placement: &sessionpb.SessionPlacement{Kind: &sessionpb.SessionPlacement_CentralSamplerV1{CentralSamplerV1: &sessionpb.CentralSamplerV1Placement{}}},
		Status: &dispatcherpb.SessionStatus{
			Admission:           dispatcherpb.SessionStatus_ADMISSION_CLOSED,
			Materialization:     dispatcherpb.SessionStatus_SESSION_MATERIALIZATION_FAILED,
			RequiredEnvironment: dispatcherpb.SessionStatus_REQUIRED_ENVIRONMENT_DELETED,
			Activity:            &dispatcherpb.SessionActivity{Kind: &dispatcherpb.SessionActivity_Unknown_{Unknown: &dispatcherpb.SessionActivity_Unknown{}}},
		},
	}
	fake := &migrationDispatcher{sessions: map[string]*dispatcherpb.Session{id: session}}
	var output bytes.Buffer
	if err := migrateArchivedSessions(ctx, db, fake, true, "", &output); err == nil || len(fake.calls) != 0 {
		t.Fatalf("unknown activity allowed without review: %v %v", fake.calls, err)
	}
	if err := migrateArchivedSessions(ctx, db, fake, true, "10000000-0000-4000-8000-000000000002", &output); err == nil || len(fake.calls) != 0 {
		t.Fatalf("unmatched review allowed import: %v %v", fake.calls, err)
	}
	session.Status.Admission = dispatcherpb.SessionStatus_ADMISSION_OPEN
	if err := migrateArchivedSessions(ctx, db, fake, true, id, &output); err == nil || len(fake.calls) != 0 {
		t.Fatalf("review allowed open Session: %v %v", fake.calls, err)
	}
	session.Status.Admission = dispatcherpb.SessionStatus_ADMISSION_CLOSED
	session.Status.RequiredEnvironment = dispatcherpb.SessionStatus_REQUIRED_ENVIRONMENT_AVAILABLE
	if err := migrateArchivedSessions(ctx, db, fake, true, id, &output); err == nil || len(fake.calls) != 0 {
		t.Fatalf("review allowed a live executor: %v %v", fake.calls, err)
	}
	session.Status.RequiredEnvironment = dispatcherpb.SessionStatus_REQUIRED_ENVIRONMENT_DELETED
	session.Status.Materialization = dispatcherpb.SessionStatus_SESSION_MATERIALIZATION_ACCEPTED
	if err := migrateArchivedSessions(ctx, db, fake, true, id, &output); err == nil || len(fake.calls) != 0 {
		t.Fatalf("review allowed materialized Session: %v %v", fake.calls, err)
	}
	session.Status.Materialization = dispatcherpb.SessionStatus_SESSION_MATERIALIZATION_FAILED
	session.Placement = &sessionpb.SessionPlacement{Kind: &sessionpb.SessionPlacement_EnvironmentHosted{EnvironmentHosted: &sessionpb.EnvironmentHostedPlacement{}}}
	if err := migrateArchivedSessions(ctx, db, fake, true, id, &output); err == nil || len(fake.calls) != 0 {
		t.Fatalf("review allowed hosted Session: %v %v", fake.calls, err)
	}
	session.Placement = &sessionpb.SessionPlacement{Kind: &sessionpb.SessionPlacement_CentralSamplerV1{CentralSamplerV1: &sessionpb.CentralSamplerV1Placement{}}}
	const otherID = "10000000-0000-4000-8000-000000000002"
	if _, err := db.ExecContext(ctx, "INSERT INTO thread (id, created_at, archived) VALUES ($1,now(),true)", otherID); err != nil {
		t.Fatal(err)
	}
	fake.sessions[otherID] = &dispatcherpb.Session{SessionId: otherID, Status: &dispatcherpb.SessionStatus{Admission: dispatcherpb.SessionStatus_ADMISSION_CLOSED}}
	if err := migrateArchivedSessions(ctx, db, fake, true, id, &output); err == nil || len(fake.calls) != 0 {
		t.Fatalf("review allowed another unknown Session: %v %v", fake.calls, err)
	}
	delete(fake.sessions, otherID)
	if _, err := db.ExecContext(ctx, "DELETE FROM thread WHERE id=$1", otherID); err != nil {
		t.Fatal(err)
	}
	output.Reset()
	if err := migrateArchivedSessions(ctx, db, fake, true, id, &output); err != nil || !session.Status.Archived {
		t.Fatalf("reviewed import: %v %v", fake.calls, err)
	}
	if !bytes.Contains(output.Bytes(), []byte(`"reviewed_absent_central":true`)) {
		t.Fatalf("review omitted from audit output: %s", &output)
	}
	if err := migrateArchivedSessions(ctx, db, fake, true, id, &output); err != nil {
		t.Fatalf("retry after reviewed import: %v", err)
	}
}

type legacyCloser struct {
	sessions map[string]*dispatcherpb.Session
	calls    []string
	fail     string
}

func (f *legacyCloser) CloseSession(_ context.Context, request *dispatcherpb.CloseSessionRequest) (*dispatcherpb.CloseSessionResponse, error) {
	id := request.GetSessionId()
	f.calls = append(f.calls, id)
	if id == f.fail {
		return nil, errors.New("injected failure")
	}
	session := f.sessions[id]
	if session == nil {
		return nil, status.Error(codes.NotFound, "Session not found")
	}
	session.Status.Admission = dispatcherpb.SessionStatus_ADMISSION_CLOSED
	return &dispatcherpb.CloseSessionResponse{Session: session}, nil
}

func TestCloseLegacyArchivedSessionsRetriesWithoutChangingMetadata(t *testing.T) {
	ctx := t.Context()
	db := postgres.Open(t, archiveDatabase.Clone(t))
	const first = "10000000-0000-4000-8000-000000000001"
	const second = "10000000-0000-4000-8000-000000000002"
	const missing = "10000000-0000-4000-8000-000000000003"
	const visible = "10000000-0000-4000-8000-000000000004"
	if _, err := db.ExecContext(ctx, "INSERT INTO thread (id, created_at, archived) VALUES ($1,now(),true),($2,now(),true),($3,now(),true),($4,now(),false)", first, second, missing, visible); err != nil {
		t.Fatal(err)
	}
	open := func(id string) *dispatcherpb.Session {
		return &dispatcherpb.Session{SessionId: id, Status: &dispatcherpb.SessionStatus{Admission: dispatcherpb.SessionStatus_ADMISSION_OPEN}}
	}
	fake := &legacyCloser{sessions: map[string]*dispatcherpb.Session{first: open(first), second: open(second), visible: open(visible)}, fail: second}
	var output bytes.Buffer
	if err := closeLegacyArchivedSessions(ctx, db, fake, &output); err == nil {
		t.Fatal("expected failure after first close")
	}
	if fake.sessions[first].GetStatus().GetAdmission() != dispatcherpb.SessionStatus_ADMISSION_CLOSED || fake.sessions[second].GetStatus().GetAdmission() != dispatcherpb.SessionStatus_ADMISSION_OPEN {
		t.Fatalf("partial result: %+v", fake.sessions)
	}
	fake.fail = ""
	output.Reset()
	if err := closeLegacyArchivedSessions(ctx, db, fake, &output); err != nil {
		t.Fatalf("retry: %v", err)
	}
	if fake.sessions[second].GetStatus().GetAdmission() != dispatcherpb.SessionStatus_ADMISSION_CLOSED || fake.sessions[visible].GetStatus().GetAdmission() != dispatcherpb.SessionStatus_ADMISSION_OPEN {
		t.Fatalf("unexpected admissions: %+v", fake.sessions)
	}
	if !bytes.Contains(output.Bytes(), []byte(`"result":"not_found"`)) {
		t.Fatalf("missing Session omitted from output: %s", &output)
	}
	var archived int
	if err := db.QueryRowContext(ctx, "SELECT count(*) FROM thread WHERE archived").Scan(&archived); err != nil || archived != 3 {
		t.Fatalf("App archive metadata changed: %d %v", archived, err)
	}
}

func TestArchiveMigrationPreservesHistoricalThreadsAndRetries(t *testing.T) {
	ctx := t.Context()
	db := postgres.Open(t, archiveDatabase.Clone(t))
	const live = "10000000-0000-4000-8000-000000000001"
	const historical = "10000000-0000-4000-8000-000000000002"
	const historicalWithoutHistory = "10000000-0000-4000-8000-000000000003"
	if _, err := db.ExecContext(ctx, "INSERT INTO thread (id, created_at, archived) VALUES ($1,now(),true),($2,now(),true),($3,now(),true)", live, historical, historicalWithoutHistory); err != nil {
		t.Fatal(err)
	}
	fake := &migrationDispatcher{sessions: map[string]*dispatcherpb.Session{live: migrationClosed(live)}, fail: historicalWithoutHistory}
	var output bytes.Buffer
	if err := migrateArchivedSessions(ctx, db, fake, true, "", &output); err == nil {
		t.Fatal("expected partial historical import failure")
	}
	if !fake.sessions[live].GetStatus().GetArchived() || !fake.historical[historical].GetArchived() {
		t.Fatal("earlier imports were not retained")
	}
	fake.fail = ""
	output.Reset()
	if err := migrateArchivedSessions(ctx, db, fake, true, "", &output); err != nil {
		t.Fatalf("retry historical import: %v", err)
	}
	if !fake.historical[historicalWithoutHistory].GetArchived() || fake.sessions[historical] != nil || fake.sessions[historicalWithoutHistory] != nil {
		t.Fatalf("historical IDs not preserved as non-Sessions: %+v", fake)
	}
	var retained int
	if err := db.QueryRowContext(ctx, "SELECT count(*) FROM thread WHERE archived").Scan(&retained); err != nil || retained != 3 {
		t.Fatalf("App metadata changed: %d %v", retained, err)
	}
}

func TestArchiveMigrationRejectsUnexpectedHistoricalArchives(t *testing.T) {
	ctx := t.Context()
	db := postgres.Open(t, archiveDatabase.Clone(t))
	const id = "10000000-0000-4000-8000-000000000001"
	const unexpected = "10000000-0000-4000-8000-000000000002"
	if _, err := db.ExecContext(ctx, "INSERT INTO thread (id, created_at, archived) VALUES ($1,now(),true)", id); err != nil {
		t.Fatal(err)
	}
	fake := &migrationDispatcher{
		sessions: map[string]*dispatcherpb.Session{id: migrationClosed(id)},
		historical: map[string]*dispatcherpb.HistoricalThread{
			unexpected: {SessionId: unexpected, Archived: true},
		},
	}
	var output bytes.Buffer
	if err := migrateArchivedSessions(ctx, db, fake, true, "", &output); err == nil || len(fake.calls) != 0 {
		t.Fatalf("unexpected Dispatcher archive allowed writes: %v %v", fake.calls, err)
	}
	if !bytes.Contains(output.Bytes(), []byte("Dispatcher archive has no matching App archive flag")) {
		t.Fatalf("unexpected archive was not reported: %s", &output)
	}
}
