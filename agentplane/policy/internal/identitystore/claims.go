package identitystore

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/agentydragon/ducktape/agentplane/policy/internal/sqlcdb"

	"github.com/agentydragon/ducktape/agentplane/postgres"
	"github.com/google/uuid"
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
	rows, err := sqlcdb.New(tx).Claims(ctx, uid, maxReportedClaims)
	if err != nil {
		return fmt.Errorf("read Identity claims: %w", err)
	}
	var claimed ClaimedError
	for _, row := range rows {
		claimed.Claims = append(claimed.Claims, Claim{OwnerKind: row.OwnerKind, Key: row.ClaimKey})
	}
	if len(claimed.Claims) > 0 {
		return &claimed
	}
	return nil
}

// ErrLoginIdentity refuses a claim while OIDC logins and claim-backed workloads cannot share an Identity.
var ErrLoginIdentity = errors.New("an Identity with an OIDC login cannot be claimed")

// lockClaimTarget checks the UID, any supplied name and whether the Identity can be claimed.
// Delete and Withdraw lock the row for update before they read the claims, so a claim written under this lock either
// precedes that read, which then refuses, or follows the deletion, which this then does not find.
func lockClaimTarget(ctx context.Context, tx *sql.Tx, name string, uid uuid.UUID) error {
	target, err := sqlcdb.New(tx).LockClaimOwner(ctx, uid)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return ErrNotFound
	case err != nil:
		return fmt.Errorf("lock Identity: %w", err)
	case name != "" && name != target.Name:
		return ErrNotFound
	case target.HasOidcLogin:
		return ErrLoginIdentity
	}
	return nil
}

// insertClaim records the claim; one already there stays as it is. Its time is the insert's, not the transaction's
// start, so that it follows any sync fence the insert follows.
func insertClaim(ctx context.Context, tx *sql.Tx, uid uuid.UUID, ownerKind, key string) error {
	if err := sqlcdb.New(tx).InsertClaim(ctx, uid, string(ownerKind), key); err != nil {
		return fmt.Errorf("insert Identity claim: %w", err)
	}
	return nil
}

// RegisterClaim records ownerKind's claim key on the live Identity name with UID uid and returns the record-set
// revision it was stored at. A repeat is the same claim.
func (s *Store) RegisterClaim(ctx context.Context, ownerKind, name string, uid uuid.UUID, key string) (int64, error) {
	var revision int64
	err := postgres.Transaction(ctx, s.db, sql.TxOptions{}, func(tx *sql.Tx) error {
		if err := lockClaimTarget(ctx, tx, name, uid); err != nil {
			return err
		}
		if err := insertClaim(ctx, tx, uid, ownerKind, key); err != nil {
			return err
		}
		value, err := sqlcdb.New(tx).IdentityRevision(ctx)
		revision = value
		if err != nil {
			return fmt.Errorf("read Identity revision: %w", err)
		}
		return nil
	})
	return revision, err
}

// ReleaseClaim removes ownerKind's claim key on the Identity incarnation uid. An unknown claim is released.
func (s *Store) ReleaseClaim(ctx context.Context, ownerKind string, uid uuid.UUID, key string) error {
	if err := sqlcdb.New(s.db).DeleteClaim(ctx, uid, string(ownerKind), key); err != nil {
		return fmt.Errorf("delete Identity claim: %w", err)
	}
	return nil
}

// ClaimFence is the instant a sync starts, on the database's clock: a sync replaces only claims registered before it.
func (s *Store) ClaimFence(ctx context.Context) (time.Time, error) {
	fence, err := sqlcdb.New(s.db).Fence(ctx)
	if err != nil {
		return time.Time{}, fmt.Errorf("read database clock: %w", err)
	}
	return fence, nil
}

// SyncClaims replaces ownerKind's claims registered before fence with the eligible claims sent.
// Claims for dead incarnations and Identities with OIDC logins are returned without storing them.
// Claims registered at or after fence stay.
func (s *Store) SyncClaims(ctx context.Context, ownerKind string, fence time.Time, sent []SyncClaim) ([]SyncClaim, error) {
	var gone []SyncClaim
	err := postgres.Transaction(ctx, s.db, sql.TxOptions{}, func(tx *sql.Tx) error {
		gone = nil
		var uids []uuid.UUID
		var keys []string
		for _, claim := range sent {
			err := lockClaimTarget(ctx, tx, claim.Name, claim.UID)
			switch {
			case errors.Is(err, ErrNotFound), errors.Is(err, ErrLoginIdentity):
				gone = append(gone, claim)
				continue
			case err != nil:
				return err
			}
			if err := insertClaim(ctx, tx, claim.UID, ownerKind, claim.Key); err != nil {
				return err
			}
			uids, keys = append(uids, claim.UID), append(keys, claim.Key)
		}
		if err := sqlcdb.New(tx).DeleteStaleClaims(ctx, sqlcdb.DeleteStaleClaimsParams{
			OwnerKind:    string(ownerKind),
			RegisteredAt: fence,
			Uids:         uids,
			Keys:         keys,
		}); err != nil {
			return fmt.Errorf("delete stray Identity claims: %w", err)
		}
		return nil
	})
	return gone, err
}
