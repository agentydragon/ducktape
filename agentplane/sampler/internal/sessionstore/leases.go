package sessionstore

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/agentydragon/ducktape/agentplane/postgres/lease"
	sessionpb "github.com/agentydragon/ducktape/agentplane/proto/session"
	samplerpb "github.com/agentydragon/ducktape/agentplane/sampler/api/samplerpb"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/intentrecord"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/sqlcdb"
	"github.com/agentydragon/ducktape/agentplane/sampler/protocol"
	"github.com/google/uuid"
	"google.golang.org/protobuf/proto"
)

// settledSetupStates are the setup states in which a block is settleable; see RecoverableSessions in
// sqlcdb/recovery.sql.
var settledSetupStates = []int32{
	int32(sessionpb.SetupState_SETUP_STATE_NOT_REQUIRED), int32(sessionpb.SetupState_SETUP_STATE_SUCCEEDED),
}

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
	return sqlcdb.New(s.db).RecoverableSessions(ctx, sqlcdb.RecoverableSessionsParams{
		Exclude: exclude, InstanceID: instanceID, RunningSetupState: int32(sessionpb.SetupState_SETUP_STATE_RUNNING),
		AcceptedOutcome: int32(samplerpb.CommandOutcome_COMMAND_OUTCOME_ACCEPTED), SettledSetupStates: settledSetupStates, RowLimit: int32(limit),
	})
}

// OwnedWork returns pending work for the leases held by this runtime, including idle residents.
func (s *Store) OwnedWork(ctx context.Context, tokens []string) ([]string, error) {
	ctx, cancel := context.WithTimeout(ctx, s.operationTimeout)
	defer cancel()
	if len(tokens) == 0 {
		return nil, nil
	}
	return sqlcdb.New(s.db).OwnedWork(ctx, tokens, int32(sessionpb.SetupState_SETUP_STATE_RUNNING),
		int32(samplerpb.CommandOutcome_COMMAND_OUTCOME_ACCEPTED))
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
		released, err := proto.Marshal(&intentrecord.TurnInterruptResult{
			Outcome: &intentrecord.TurnInterruptResult_OwnerReleased{OwnerReleased: &intentrecord.OwnerReleased{}},
		})
		if err != nil {
			return err
		}
		if err := sqlcdb.New(tx).SettlePendingInterrupts(ctx, released, owner.ConversationID, int32(owner.Generation)); err != nil {
			return err
		}
		return notifyWork(ctx, tx)
	})
}
