package server

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/agentydragon/ducktape/agentplane/app/internal/sessionclient"
	"github.com/agentydragon/ducktape/agentplane/app/internal/settings"
	harnesshostpb "github.com/agentydragon/ducktape/agentplane/harness_host/harnesshostpb"
	"github.com/agentydragon/ducktape/agentplane/postgres"
	sessionpb "github.com/agentydragon/ducktape/agentplane/proto/session"
	dispatcherpb "github.com/agentydragon/ducktape/agentplane/session_dispatcher/dispatcher/api/session/session_dispatcherpb"
	"github.com/google/uuid"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

type archiveMigrationClient interface {
	GetSession(context.Context, *dispatcherpb.GetSessionRequest) (*dispatcherpb.GetSessionResponse, error)
	ListSessions(context.Context, *dispatcherpb.ListSessionsRequest) (*dispatcherpb.ListSessionsResponse, error)
	ArchiveSession(context.Context, *dispatcherpb.ArchiveSessionRequest) (*dispatcherpb.ArchiveSessionResponse, error)
	ArchiveHistoricalThread(context.Context, *dispatcherpb.ArchiveHistoricalThreadRequest) (*dispatcherpb.ArchiveHistoricalThreadResponse, error)
	ListHistoricalThreads(context.Context, *dispatcherpb.ListHistoricalThreadsRequest) (*dispatcherpb.ListHistoricalThreadsResponse, error)
}

type archiveMigrationRow struct {
	SessionID             string `json:"session_id"`
	Issue                 string `json:"issue,omitempty"`
	Archived              bool   `json:"already_archived"`
	Historical            bool   `json:"historical"`
	ReviewedAbsentCentral bool   `json:"reviewed_absent_central,omitempty"`
}

// RunArchiveMigration reads the App's archived IDs and imports them into Dispatcher. It must run
// with every ordinary App replica stopped: those replicas can still write the old flag or reopen a
// Session. An exclusive operator-controlled cutover must also fence external command senders.
// The table lock protects the snapshot from App database writes during this invocation; it cannot
// prevent a stopped old writer from restarting after the lock is released.
func RunArchiveMigration(ctx context.Context, config settings.Config, apply bool, reviewedAbsentCentral string, out io.Writer) error {
	if reviewedAbsentCentral != "" {
		id, err := uuid.Parse(reviewedAbsentCentral)
		if err != nil || id.String() != reviewedAbsentCentral {
			return errors.New("reviewed absent central Session ID must be a canonical UUID")
		}
	}
	db, err := postgres.Open(ctx, config.DatabaseURL, 2, 1)
	if err != nil {
		return err
	}
	defer db.Close()
	client, err := sessionclient.NewSessionDispatcherClient(sessionclient.SessionDispatcherConfig{
		TLS: config.SessionDispatcherTLS, Target: config.SessionDispatcherTarget, TokenFile: config.SessionDispatcherTokenFile,
		Timeout: time.Duration(config.SessionDispatcherRequestTimeoutSecs * float64(time.Second)),
	})
	if err != nil {
		return err
	}
	return migrateArchivedSessions(ctx, db, client, apply, reviewedAbsentCentral, out)
}

// RunCloseLegacyArchivedSessions closes admission for the App's archived Threads.
// CloseSession may interrupt an observed turn. It does not delete History or archive
// Dispatcher state; this command can be retried after a partial failure.
func RunCloseLegacyArchivedSessions(ctx context.Context, config settings.Config, out io.Writer) error {
	db, err := postgres.Open(ctx, config.DatabaseURL, 2, 1)
	if err != nil {
		return err
	}
	defer db.Close()
	client, err := sessionclient.NewSessionDispatcherClient(sessionclient.SessionDispatcherConfig{
		TLS: config.SessionDispatcherTLS, Target: config.SessionDispatcherTarget, TokenFile: config.SessionDispatcherTokenFile,
		Timeout: time.Duration(config.SessionDispatcherRequestTimeoutSecs * float64(time.Second)),
	})
	if err != nil {
		return err
	}
	return closeLegacyArchivedSessions(ctx, db, client, out)
}

type legacySessionCloser interface {
	CloseSession(context.Context, *dispatcherpb.CloseSessionRequest) (*dispatcherpb.CloseSessionResponse, error)
}

// closeLegacyArchivedSessions locks App archive flags during the operation, so a
// concurrently unarchived Thread cannot be closed from a stale snapshot. Missing
// Sessions remain in App metadata for reconciliation with retained History.
func closeLegacyArchivedSessions(ctx context.Context, db *sql.DB, client legacySessionCloser, out io.Writer) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, "LOCK TABLE thread IN SHARE MODE"); err != nil {
		return fmt.Errorf("lock App Thread metadata: %w", err)
	}
	rows, err := tx.QueryContext(ctx, "SELECT id::text FROM thread WHERE archived ORDER BY id")
	if err != nil {
		return err
	}
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return err
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()
	encoder := json.NewEncoder(out)
	for _, id := range ids {
		result, err := client.CloseSession(ctx, &dispatcherpb.CloseSessionRequest{SessionId: id})
		if status.Code(err) == codes.NotFound {
			if err := encoder.Encode(map[string]string{"session_id": id, "result": "not_found"}); err != nil {
				return err
			}
			continue
		}
		if err != nil {
			return fmt.Errorf("close %s (retry after resolving the error): %w", id, err)
		}
		if result.GetSession().GetSessionId() != id || result.GetSession().GetStatus().GetAdmission() != dispatcherpb.SessionStatus_ADMISSION_CLOSED {
			return fmt.Errorf("close %s returned an inconsistent Session", id)
		}
		if err := encoder.Encode(map[string]string{"session_id": id, "result": "closed"}); err != nil {
			return err
		}
	}
	return nil
}

func migrateArchivedSessions(ctx context.Context, db *sql.DB, client archiveMigrationClient, apply bool, reviewedAbsentCentral string, out io.Writer) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, "LOCK TABLE thread IN SHARE MODE"); err != nil {
		return fmt.Errorf("lock App Thread metadata: %w", err)
	}
	rows, err := tx.QueryContext(ctx, "SELECT id::text FROM thread WHERE archived ORDER BY id")
	if err != nil {
		return err
	}
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return err
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()

	historical, err := dispatcherHistoricalThreads(ctx, client)
	if err != nil {
		return fmt.Errorf("list Dispatcher historical Threads: %w", err)
	}
	inventory := make([]archiveMigrationRow, 0, len(ids))
	blocked := false
	reviewedFound := false
	for _, id := range ids {
		item := archiveMigrationRow{SessionID: id}
		response, err := client.GetSession(ctx, &dispatcherpb.GetSessionRequest{SessionId: id})
		if status.Code(err) == codes.NotFound {
			item.Historical = true
			item.Archived = historical[id]
		} else if err != nil {
			item.Issue = err.Error()
		} else if _, duplicate := historical[id]; duplicate {
			item.Issue = "Dispatcher returned both a Session and a historical Thread"
		} else if response.GetSession().GetSessionId() != id {
			item.Issue = "Dispatcher returned a different Session"
		} else {
			item.Archived = response.GetSession().GetStatus().GetArchived()
			if id == reviewedAbsentCentral {
				reviewedFound = true
				if !reviewableAbsentCentral(response.GetSession()) {
					item.Issue = "reviewed Session is not a closed failed central Session with a deleted executor and unknown activity"
				} else {
					item.ReviewedAbsentCentral = true
				}
			} else if !item.Archived {
				item.Issue = archiveMigrationIssue(response.GetSession())
			}
		}
		blocked = blocked || item.Issue != ""
		inventory = append(inventory, item)
	}
	appIDs := make(map[string]bool, len(ids))
	for _, id := range ids {
		appIDs[id] = true
	}
	archived, err := dispatcherArchivedSessions(ctx, client)
	if err != nil {
		return fmt.Errorf("list Dispatcher Sessions: %w", err)
	}
	for _, id := range archived {
		if !appIDs[id] {
			inventory = append(inventory, archiveMigrationRow{SessionID: id, Archived: true, Issue: "Dispatcher archive has no matching App archive flag"})
			blocked = true
		}
	}
	if err := json.NewEncoder(out).Encode(inventory); err != nil {
		return err
	}
	if reviewedAbsentCentral != "" && !reviewedFound {
		return errors.New("reviewed central Session was not found in the App archive snapshot")
	}
	if !apply {
		return nil
	}
	if blocked {
		return errors.New("archive migration is blocked; resolve every reported issue before applying")
	}
	for _, item := range inventory {
		if item.Archived {
			continue
		}
		if item.Historical {
			result, err := client.ArchiveHistoricalThread(ctx, &dispatcherpb.ArchiveHistoricalThreadRequest{SessionId: item.SessionID})
			if err != nil {
				return fmt.Errorf("archive historical Thread %s (retry after resolving the error): %w", item.SessionID, err)
			}
			if result.GetThread().GetSessionId() != item.SessionID || !result.GetThread().GetArchived() {
				return fmt.Errorf("archive historical Thread %s returned an inconsistent record", item.SessionID)
			}
			continue
		}
		result, err := client.ArchiveSession(ctx, &dispatcherpb.ArchiveSessionRequest{SessionId: item.SessionID})
		if err != nil {
			return fmt.Errorf("archive %s (retry the same migration after resolving the error): %w", item.SessionID, err)
		}
		if result.GetSession().GetSessionId() != item.SessionID || !result.GetSession().GetStatus().GetArchived() || result.GetSession().GetStatus().GetAdmission() != dispatcherpb.SessionStatus_ADMISSION_CLOSED {
			return fmt.Errorf("archive %s returned an inconsistent Session", item.SessionID)
		}
	}
	verified, err := dispatcherArchivedSessions(ctx, client)
	if err != nil {
		return fmt.Errorf("verify Dispatcher archives: %w", err)
	}
	if len(verified) != len(appIDs) {
		return errors.New("Dispatcher archive set differs from the App archive snapshot")
	}
	verifiedIDs := make(map[string]bool, len(verified))
	for _, id := range verified {
		if !appIDs[id] {
			return fmt.Errorf("Dispatcher archive %s is absent from the App snapshot", id)
		}
		if verifiedIDs[id] {
			return fmt.Errorf("Dispatcher returned duplicate archive %s", id)
		}
		verifiedIDs[id] = true
	}
	return nil
}

// The caller attests that, under the cutover fences, the sampler has no such Session and all
// in-flight placement requests have settled. Dispatcher metadata narrows the exception further.
func reviewableAbsentCentral(session *dispatcherpb.Session) bool {
	status := session.GetStatus()
	return session.GetPlacement().GetCentralSamplerV1() != nil &&
		status.GetAdmission() == dispatcherpb.SessionStatus_ADMISSION_CLOSED &&
		status.GetMaterialization() == dispatcherpb.SessionStatus_SESSION_MATERIALIZATION_FAILED &&
		status.GetRequiredEnvironment() == dispatcherpb.SessionStatus_REQUIRED_ENVIRONMENT_DELETED &&
		status.GetActivity().GetUnknown() != nil
}

func dispatcherArchivedSessions(ctx context.Context, client archiveMigrationClient) ([]string, error) {
	var archived []string
	seen := map[string]bool{}
	pageToken := ""
	for {
		page, err := client.ListSessions(ctx, &dispatcherpb.ListSessionsRequest{Limit: 100, PageToken: pageToken})
		if err != nil {
			return nil, err
		}
		for _, session := range page.GetSessions() {
			if session.GetStatus().GetArchived() {
				archived = append(archived, session.GetSessionId())
			}
		}
		next := page.GetNextPageToken()
		if next == "" {
			break
		}
		if seen[next] {
			return nil, errors.New("Dispatcher Session page token did not advance")
		}
		seen[next] = true
		pageToken = next
	}
	historical, err := dispatcherHistoricalThreads(ctx, client)
	if err != nil {
		return nil, err
	}
	for id, isArchived := range historical {
		if isArchived {
			archived = append(archived, id)
		}
	}
	return archived, nil
}

func dispatcherHistoricalThreads(ctx context.Context, client archiveMigrationClient) (map[string]bool, error) {
	records := map[string]bool{}
	seen := map[string]bool{}
	pageToken := ""
	for {
		page, err := client.ListHistoricalThreads(ctx, &dispatcherpb.ListHistoricalThreadsRequest{Limit: 100, PageToken: pageToken})
		if err != nil {
			return nil, err
		}
		for _, thread := range page.GetThreads() {
			id := thread.GetSessionId()
			if id == "" {
				return nil, errors.New("Dispatcher returned a historical Thread without an ID")
			}
			if _, duplicate := records[id]; duplicate {
				return nil, fmt.Errorf("Dispatcher returned duplicate historical Thread %s", id)
			}
			records[id] = thread.GetArchived()
		}
		next := page.GetNextPageToken()
		if next == "" {
			return records, nil
		}
		if seen[next] {
			return nil, errors.New("Dispatcher historical Thread page token did not advance")
		}
		seen[next] = true
		pageToken = next
	}
}

// Require an operator to close each legacy-archived Session before importing it. This prevents the
// migration itself from silently initiating interruption; unknown activity or unfinished work also
// requires investigation before the cutover proceeds.
func archiveMigrationIssue(session *dispatcherpb.Session) string {
	status := session.GetStatus()
	if status.GetAdmission() != dispatcherpb.SessionStatus_ADMISSION_CLOSED {
		return "Session is not closed; close and reconcile it before import"
	}
	switch activity := status.GetActivity().GetKind().(type) {
	case *dispatcherpb.SessionActivity_EnvironmentDown_:
		if activity.EnvironmentDown.GetCause() == dispatcherpb.SessionActivity_EnvironmentDown_SUSPENDED || activity.EnvironmentDown.GetCause() == dispatcherpb.SessionActivity_EnvironmentDown_DELETED {
			return ""
		}
	case *dispatcherpb.SessionActivity_Observed:
		observed := activity.Observed
		if observed.GetSessionId() != session.GetSessionId() {
			break
		}
		if observed.GetActiveTurnId() != "" || observed.GetPendingCommands() != 0 {
			return "Session still has an active turn or pending commands"
		}
		var setup sessionpb.SetupState
		switch host := observed.GetHost().(type) {
		case *harnesshostpb.Session_EnvironmentHosted:
			setup = host.EnvironmentHosted.GetSetup()
			switch host.EnvironmentHosted.GetHarness().GetState() {
			case harnesshostpb.HarnessAttachment_STATE_DETACHED, harnesshostpb.HarnessAttachment_STATE_ATTACHED:
			default:
				return "harness state is starting or unknown"
			}
		case *harnesshostpb.Session_CentralSamplerV1:
			setup = host.CentralSamplerV1.GetSetup()
		default:
			return "host state is unknown"
		}
		switch setup {
		case sessionpb.SetupState_SETUP_STATE_NOT_REQUIRED, sessionpb.SetupState_SETUP_STATE_SUCCEEDED, sessionpb.SetupState_SETUP_STATE_FAILED, sessionpb.SetupState_SETUP_STATE_INTERRUPTED:
			return ""
		default:
			return "setup is running or unknown"
		}
	}
	return "Session activity is unknown"
}
