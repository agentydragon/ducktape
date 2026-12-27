package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	dispatcherpb "github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/api/session_dispatcherpb"
	"github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/internal/sqlcdb"
	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"
	"google.golang.org/protobuf/proto"
)

// SessionSubscriptionsDue pages by assignment, including pending watches. A
// concurrent change behind the cursor wakes another pass from the beginning.
func (s *Store) SessionSubscriptionsDue(ctx context.Context, after string, limit int, caller ServiceCaller) ([]sqlcdb.SessionSubscriptionsDueRow, error) {
	return s.q.SessionSubscriptionsDue(ctx, caller.SPIFFEID, after, int32(limit))
}

// SessionSnapshot checks the recipient's access and prepares an inbox payload
// only for a changed status. A nil comparison leaves the watch unadvanced.
type SessionSnapshot func(recipient *identitypb.Identity, target *Session, previous *dispatcherpb.SessionStatus) (payload []byte, comparison *dispatcherpb.SessionStatus, err error)

// DeliverSessionSnapshot serializes concurrent providers, close and cancellation
// on the same locks as other mailbox events. Read current state after locking,
// and commit the comparison checkpoint and inbox entries together.
func (s *Store) DeliverSessionSnapshot(ctx context.Context, sessionID, id string, caller ServiceCaller, snapshot SessionSnapshot) error {
	return s.transaction(ctx, func(tx *sql.Tx, q *sqlcdb.Queries) error {
		mailbox, err := lockMailbox(ctx, q, sessionID, caller)
		if err != nil || mailbox.Closed {
			return err
		}
		watch, err := q.LockSessionSubscription(ctx, caller.SPIFFEID, id, sessionID)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		if watch.ExecutionIdentityUID == nil || watch.WatchedSessionID == sessionID {
			return nil
		}
		target, err := getSession(ctx, q, watch.WatchedSessionID)
		if err != nil || target.Version <= watch.ObservedVersion {
			return err
		}
		recipient := &identitypb.Identity{Name: watch.ExecutionIdentityName.String, Uid: watch.ExecutionIdentityUID.String()}
		var previous *dispatcherpb.SessionStatus
		if watch.ObservedVersion != 0 {
			previous = new(dispatcherpb.SessionStatus)
			if err := proto.Unmarshal(watch.ObservedStatus, previous); err != nil {
				return err
			}
		}
		payload, comparison, err := snapshot(recipient, target, previous)
		if err != nil || comparison == nil {
			return err
		}
		if payload != nil {
			if !watch.Accepted.Valid {
				decision, err := recordSubscriptionDecision(ctx, tx, q, mailbox, "sessions", id, SubscriptionDecision{Accepted: true})
				if err != nil {
					return err
				}
				mailbox.LastCursor = decision.Cursor
			}
			if _, err := appendMailboxEvent(ctx, tx, q, mailbox, MailboxEvent{
				Provider: "sessions", SourceEventKey: fmt.Sprintf("session:%s:%d", id, target.Version),
				SubscriptionIDs: []string{id}, Payload: payload,
			}); err != nil {
				return err
			}
		}
		data, err := proto.Marshal(comparison)
		if err != nil {
			return err
		}
		return q.ObserveSessionSubscription(ctx, id, target.Version, data)
	})
}
