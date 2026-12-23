package sessionstore

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/agentydragon/ducktape/agentplane/postgres"
	"github.com/agentydragon/ducktape/agentplane/postgres/lease"
	sessionpb "github.com/agentydragon/ducktape/agentplane/proto/session"
	samplerpb "github.com/agentydragon/ducktape/agentplane/sampler/api/samplerpb"
	"github.com/agentydragon/ducktape/agentplane/sampler/protocol"
	"github.com/google/uuid"
	"github.com/lib/pq"
)

// Work scans select on durable pending work only. The conversation's `stopped` flag stays set
// after a rejected turn until the next command is processed, so filtering on it hid queued input
// whose direct wake reached a retiring driver or another replica.
const sessionWork = `(ss.setup_state=$2
		OR EXISTS(SELECT 1 FROM sampler_command cmd WHERE cmd.session_id=ss.id AND cmd.outcome=$3)
		OR EXISTS(SELECT 1 FROM sampler_cell cell WHERE cell.conversation_id=c.id AND cell.status='live')
		OR EXISTS(SELECT 1 FROM sampler_process proc WHERE proc.conversation_id=c.id AND proc.status NOT IN ('exited','exited_unread','abandoned'))
		OR EXISTS(SELECT 1 FROM sampler_intent intent WHERE intent.conversation_id=c.id AND intent.result_json IS NULL))`

// settleableBlock holds for a blocked Session (alias ss, its conversation c) that nothing outside
// the Sampler can still change: setup finished, no cell or process is live, and every unresolved
// intent is a provider sampling request, which is not an external mutation. Such a block came from
// a failure around that request, such as a database stall, and settles at the next claim.
// Compaction keeps its operator boundary.
var settleableBlock = fmt.Sprintf(`(ss.blocked AND ss.setup_state IN (%d,%d)
		AND NOT EXISTS(SELECT 1 FROM sampler_intent intent WHERE intent.conversation_id=c.id AND intent.result_json IS NULL
			AND intent.effect_kind<>'sampling')
		AND NOT EXISTS(SELECT 1 FROM sampler_cell cell WHERE cell.conversation_id=c.id AND cell.status='live')
		AND NOT EXISTS(SELECT 1 FROM sampler_process proc WHERE proc.conversation_id=c.id AND proc.status NOT IN ('exited','exited_unread','abandoned'))
		AND (c.pending_intent_kind IS NULL OR c.pending_intent_kind='sampling'))`,
	int32(sessionpb.SetupState_SETUP_STATE_NOT_REQUIRED), int32(sessionpb.SetupState_SETUP_STATE_SUCCEEDED))

// RecoverableSessions lists unowned Sessions with pending work or a settleable block. A blocked
// Session is included when its recorded JavaScript host is not instanceID, or when its block is
// settleable: the owner that claims it settles the lost work in ReconcileCodeHostLoss and unblocks
// it, so a wedge never outlives the host or the failure that caused it. A block that executor work
// keeps, recorded on the host still serving the Session, waits for its operator.
func (s *Store) RecoverableSessions(ctx context.Context, exclude []string, limit int, instanceID string) ([]string, error) {
	ctx, cancel := context.WithTimeout(ctx, s.operationTimeout)
	defer cancel()
	if limit <= 0 {
		return nil, protocol.ErrInvalid
	}
	if _, err := uuid.Parse(instanceID); err != nil {
		return nil, protocol.ErrInvalid
	}
	if exclude == nil {
		exclude = []string{}
	}
	return postgres.QueryColumn[string](ctx, s.db, `SELECT ss.id FROM sampler_session ss JOIN sampler_conversation c ON c.id=ss.conversation_id
		WHERE (c.owner IS NULL OR c.lease_until IS NULL OR c.lease_until<=clock_timestamp())
		AND NOT (ss.id=ANY($1::varchar[]))
		AND ((ss.blocked=FALSE OR c.code_host_instance IS NOT NULL AND c.code_host_instance<>$5::uuid) AND `+sessionWork+`
			OR `+settleableBlock+`)
		ORDER BY ss.id LIMIT $4`, pq.Array(exclude), int32(sessionpb.SetupState_SETUP_STATE_RUNNING),
		int32(samplerpb.CommandOutcome_COMMAND_OUTCOME_ACCEPTED), limit, instanceID)
}

// OwnedWork returns pending work for the leases held by this runtime, including idle residents.
func (s *Store) OwnedWork(ctx context.Context, tokens []string) ([]string, error) {
	ctx, cancel := context.WithTimeout(ctx, s.operationTimeout)
	defer cancel()
	if len(tokens) == 0 {
		return nil, nil
	}
	return postgres.QueryColumn[string](ctx, s.db, `SELECT ss.id FROM sampler_session ss JOIN sampler_conversation c ON c.id=ss.conversation_id
		WHERE ss.blocked=FALSE AND c.owner=ANY($1::uuid[])
		AND c.lease_until>clock_timestamp() AND `+sessionWork+` ORDER BY ss.id`, pq.Array(tokens),
		int32(sessionpb.SetupState_SETUP_STATE_RUNNING), int32(samplerpb.CommandOutcome_COMMAND_OUTCOME_ACCEPTED))
}

func (s *Store) Claim(ctx context.Context, conversationID string, duration time.Duration) (Owner, error) {
	if duration <= 0 {
		return Owner{}, protocol.ErrInvalid
	}
	var owner Owner
	err := s.transaction(ctx, "sampler.claim_lease", func(ctx context.Context, tx *sql.Tx) error {
		held, err := ownership.Acquire(ctx, tx, []any{conversationID}, duration)
		if errors.As(err, new(*lease.HeldError)) {
			return &LostOwnershipError{Reason: "conversation already has a live sampler"}
		}
		if errors.Is(err, sql.ErrNoRows) {
			return protocol.ErrMissing
		}
		if err != nil {
			return err
		}
		owner = Owner{ConversationID: conversationID, Generation: int(held.Generation), Token: held.Holder.String()}
		return nil
	})
	return owner, err
}

func (s *Store) Renew(ctx context.Context, owner Owner, duration time.Duration) error {
	if duration <= 0 {
		return protocol.ErrInvalid
	}
	held, err := owner.lease()
	if err != nil {
		return err
	}
	return s.transaction(ctx, "sampler.renew_lease", func(ctx context.Context, tx *sql.Tx) error {
		_, err := ownership.Renew(ctx, tx, held, duration)
		if errors.Is(err, lease.ErrLost) {
			return &LostOwnershipError{}
		}
		return err
	})
}

func (s *Store) Release(ctx context.Context, owner Owner) error {
	held, err := owner.lease()
	if err != nil {
		return err
	}
	return s.transaction(ctx, "sampler.release_lease", func(ctx context.Context, tx *sql.Tx) error {
		if err := fenceOwner(ctx, tx, owner); err != nil {
			return err
		}
		if err := ownership.Release(ctx, tx, held); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `UPDATE sampler_interrupt SET result_json=$3::json WHERE conversation_id=$1 AND generation=$2 AND result_json IS NULL`,
			owner.ConversationID, owner.Generation, `{"status":"not_applied","reason":"owner completed before observing request"}`)
		if err != nil {
			return err
		}
		return notifyWork(ctx, tx)
	})
}
