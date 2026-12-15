package identitystore

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/agentydragon/ducktape/agentplane/postgres"
	"github.com/google/uuid"
	"github.com/lib/pq"
)

// maxReportedClaims bounds the claims a refusal names, so that the refusal stays a small status.
const maxReportedClaims = 100

// Claim is one owner's hold on an Identity incarnation. The caller derives OwnerKind from the owner's service
// identity, never from a request.
type Claim struct {
	OwnerKind string
	Key       string
}

// ClaimedError refuses a deletion while claims hold the Identity. It names the first maxReportedClaims, in owner
// kind and key order.
type ClaimedError struct{ Claims []Claim }

func (*ClaimedError) Error() string { return "Identity is claimed" }

// SyncClaim is one claim a sync sends, naming its Identity incarnation.
type SyncClaim struct {
	Name string
	UID  uuid.UUID
	Key  string
}

// refuseWhileClaimed returns a *ClaimedError when claims hold the Identity uid. The caller holds the Identity row for
// update, so no claim is registered meanwhile.
func refuseWhileClaimed(ctx context.Context, tx *sql.Tx, uid uuid.UUID) error {
	rows, err := tx.QueryContext(ctx, `SELECT owner_kind, claim_key FROM identity_claim WHERE identity_uid = $1
		ORDER BY owner_kind, claim_key LIMIT $2`, uid, maxReportedClaims)
	if err != nil {
		return fmt.Errorf("read Identity claims: %w", err)
	}
	defer rows.Close()
	var claimed ClaimedError
	for rows.Next() {
		var claim Claim
		if err := rows.Scan(&claim.OwnerKind, &claim.Key); err != nil {
			return fmt.Errorf("read Identity claim: %w", err)
		}
		claimed.Claims = append(claimed.Claims, claim)
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("read Identity claims: %w", err)
	}
	if len(claimed.Claims) > 0 {
		return &claimed
	}
	return nil
}

// shareLive locks the live Identity name with UID uid against deletion until tx ends, reporting whether there is one.
// Delete and Withdraw lock the row for update before they read the claims, so a claim written under this lock either
// precedes that read, which then refuses, or follows the deletion, which this then does not find.
func shareLive(ctx context.Context, tx *sql.Tx, name string, uid uuid.UUID) (bool, error) {
	var found uuid.UUID
	err := tx.QueryRowContext(ctx, `SELECT uid FROM identity WHERE uid = $1 AND name = $2 AND deleted_at IS NULL FOR SHARE`, uid, name).Scan(&found)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("lock Identity: %w", err)
	}
	return true, nil
}

// insertClaim records the claim; one already there stays as it is. Its time is the insert's, not the transaction's
// start, so that it follows any sync fence the insert follows.
func insertClaim(ctx context.Context, tx *sql.Tx, uid uuid.UUID, ownerKind, key string) error {
	if _, err := tx.ExecContext(ctx, `INSERT INTO identity_claim (identity_uid, owner_kind, claim_key, registered_at)
		VALUES ($1, $2, $3, clock_timestamp()) ON CONFLICT DO NOTHING`, uid, ownerKind, key); err != nil {
		return fmt.Errorf("insert Identity claim: %w", err)
	}
	return nil
}

// RegisterClaim records ownerKind's claim key on the live Identity name with UID uid and returns the record-set
// revision it was stored at. ErrNotFound when no live Identity has that name and UID. A repeat is the same claim.
func (s *Store) RegisterClaim(ctx context.Context, ownerKind, name string, uid uuid.UUID, key string) (int64, error) {
	var revision int64
	err := postgres.Transaction(ctx, s.db, sql.TxOptions{}, func(tx *sql.Tx) error {
		live, err := shareLive(ctx, tx, name, uid)
		switch {
		case err != nil:
			return err
		case !live:
			return ErrNotFound
		}
		if err := insertClaim(ctx, tx, uid, ownerKind, key); err != nil {
			return err
		}
		if err := tx.QueryRowContext(ctx, `SELECT revision FROM identity_revision`).Scan(&revision); err != nil {
			return fmt.Errorf("read Identity revision: %w", err)
		}
		return nil
	})
	return revision, err
}

// GetClaimedIdentityUID returns the live incarnation held by exactly this owner kind and key.
func (s *Store) GetClaimedIdentityUID(ctx context.Context, ownerKind, name, key string) (string, error) {
	var uid string
	err := s.db.QueryRowContext(ctx, `SELECT i.uid::text FROM identity AS i
		JOIN identity_claim AS c ON c.identity_uid = i.uid
		WHERE i.name = $1 AND i.deleted_at IS NULL AND c.owner_kind = $2 AND c.claim_key = $3`, name, ownerKind, key).Scan(&uid)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrNotFound
	}
	return uid, err
}

// ReleaseClaim removes ownerKind's claim key on the Identity incarnation uid. An unknown claim is released.
func (s *Store) ReleaseClaim(ctx context.Context, ownerKind string, uid uuid.UUID, key string) error {
	if _, err := s.db.ExecContext(ctx, `DELETE FROM identity_claim WHERE identity_uid = $1 AND owner_kind = $2 AND claim_key = $3`, uid, ownerKind, key); err != nil {
		return fmt.Errorf("delete Identity claim: %w", err)
	}
	return nil
}

// ClaimFence is the instant a sync starts, on the database's clock: a sync replaces only claims registered before it.
func (s *Store) ClaimFence(ctx context.Context) (time.Time, error) {
	var fence time.Time
	if err := s.db.QueryRowContext(ctx, `SELECT clock_timestamp()`).Scan(&fence); err != nil {
		return time.Time{}, fmt.Errorf("read database clock: %w", err)
	}
	return fence, nil
}

// SyncClaims makes ownerKind's claims registered before fence exactly the claims sent that name a live incarnation,
// and returns those that name a dead one, which it does not store. Claims registered at or after fence stay, so a
// concurrent RegisterClaim is never lost.
func (s *Store) SyncClaims(ctx context.Context, ownerKind string, fence time.Time, sent []SyncClaim) ([]SyncClaim, error) {
	var dead []SyncClaim
	err := postgres.Transaction(ctx, s.db, sql.TxOptions{}, func(tx *sql.Tx) error {
		dead = nil
		var uids []uuid.UUID
		var keys []string
		for _, claim := range sent {
			live, err := shareLive(ctx, tx, claim.Name, claim.UID)
			if err != nil {
				return err
			}
			if !live {
				dead = append(dead, claim)
				continue
			}
			if err := insertClaim(ctx, tx, claim.UID, ownerKind, claim.Key); err != nil {
				return err
			}
			uids, keys = append(uids, claim.UID), append(keys, claim.Key)
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM identity_claim AS c WHERE c.owner_kind = $1 AND c.registered_at < $2
			AND NOT EXISTS (SELECT 1 FROM unnest($3::uuid[], $4::text[]) AS kept(uid, key) WHERE kept.uid = c.identity_uid AND kept.key = c.claim_key)`,
			ownerKind, fence, pq.Array(uids), pq.Array(keys)); err != nil {
			return fmt.Errorf("delete stray Identity claims: %w", err)
		}
		return nil
	})
	return dead, err
}
