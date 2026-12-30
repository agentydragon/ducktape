package sessionstore

import (
	"context"
	"database/sql"
	"encoding/json"

	harnesshostpb "github.com/agentydragon/ducktape/agentplane/harness_host/harnesshostpb"
	"github.com/agentydragon/ducktape/agentplane/postgres"
	sessionpb "github.com/agentydragon/ducktape/agentplane/proto/session"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/sqlcdb"
	"google.golang.org/protobuf/types/known/timestamppb"
)

// HostSessions reads the caller's current Session status from one database snapshot.
// It does not take ownership leases or infer executor/Environment liveness. The active
// command has already been applied to the loop even while its run outcome remains accepted.
func (s *Store) HostSessions(ctx context.Context, ownerKey string) ([]*harnesshostpb.Session, error) {
	return s.HostSessionsByID(ctx, ownerKey, nil)
}

// HostSessionsByID restricts the snapshot to the given Session IDs. A nil slice selects all.
func (s *Store) HostSessionsByID(ctx context.Context, ownerKey string, ids []string) ([]*harnesshostpb.Session, error) {
	ctx, cancel := context.WithTimeout(ctx, s.operationTimeout)
	defer cancel()
	options := postgres.SnapshotOptions()
	tx, err := s.db.BeginTx(ctx, &options)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	rows, err := sqlcdb.New(tx).HostSessions(ctx, acceptedOutcome, ownerKey, ids)
	if err != nil {
		return nil, err
	}
	type record struct {
		session      *harnesshostpb.Session
		conversation Conversation
		blocked      bool
		detail       sql.NullString
		pending      pendingIntentColumns
	}
	records := make([]record, 0, len(rows))
	for _, row := range rows {
		host := &harnesshostpb.CentralSamplerSession{Setup: sessionpb.SetupState(row.SetupState)}
		if row.ProviderRetryNotBefore.Valid {
			var failure struct {
				Reason string `json:"failure_reason"`
			}
			if err := json.Unmarshal(row.ProviderRetryResultJson, &failure); err != nil {
				return nil, err
			}
			host.ProviderRetry = &harnesshostpb.ProviderRetry{
				FailedAttempt: uint32(row.ProviderRetryAttempt), NotBefore: timestamppb.New(row.ProviderRetryNotBefore.Time), Reason: failure.Reason,
			}
		}
		records = append(records, record{
			session: &harnesshostpb.Session{
				SessionId: row.ID, ActiveTurnId: row.ActiveTurn.String, PendingCommands: uint32(row.PendingCommands),
				Host: &harnesshostpb.Session_CentralSamplerV1{CentralSamplerV1: host},
			},
			conversation: Conversation{ID: row.ConversationID},
			blocked:      row.Blocked,
			detail:       row.BlockedReason,
			pending:      pendingIntentColumns{id: nullString(row.PendingIntentID), kind: nullString(row.PendingIntentKind)},
		})
	}
	result := make([]*harnesshostpb.Session, 0, len(records))
	for _, r := range records {
		host := r.session.GetCentralSamplerV1()
		// Failed/interrupted setup already explains this permanent refusal. It is not
		// an unconfirmed execution effect and has no Blocked cause in the contract.
		if r.blocked && host.Setup != sessionpb.SetupState_SETUP_STATE_FAILED && host.Setup != sessionpb.SetupState_SETUP_STATE_INTERRUPTED {
			r.conversation.Pending, err = r.pending.value()
			if err != nil {
				return nil, err
			}
			cause, err := findBlockingCause(ctx, tx, &r.conversation)
			if err != nil {
				return nil, err
			}
			host.Blocked = cause.hostBlocked(r.detail.String)
		}
		result = append(result, r.session)
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return result, nil
}

func (c blockingCause) hostBlocked(detail string) *harnesshostpb.Blocked {
	result := &harnesshostpb.Blocked{Detail: detail}
	switch c.kind {
	case "intent":
		result.Cause = &harnesshostpb.Blocked_UnresolvedIntent{UnresolvedIntent: &harnesshostpb.UnresolvedIntent{IntentId: c.id, Kind: c.intentKind}}
	case "cell":
		result.Cause = &harnesshostpb.Blocked_OrphanedCell{OrphanedCell: &harnesshostpb.OrphanedCell{CellId: c.id}}
	case "process":
		result.Cause = &harnesshostpb.Blocked_UnsettledProcess{UnsettledProcess: &harnesshostpb.UnsettledProcess{ProcessId: c.id}}
	default:
		result.Cause = &harnesshostpb.Blocked_UnconfirmedEffects{UnconfirmedEffects: &harnesshostpb.UnconfirmedEffects{}}
	}
	return result
}
