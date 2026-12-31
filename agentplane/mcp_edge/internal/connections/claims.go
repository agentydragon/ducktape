package connections

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/agentydragon/ducktape/agentplane/mcp_edge/internal/sqlcdb"

	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	"github.com/agentydragon/ducktape/agentplane/policy/client/identityclaims"
	"github.com/google/uuid"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// Claimer registers, with PolicyService, a claim on the Identity incarnation each Connection's typed binding names,
// so that PolicyService refuses to delete an Identity a Connection is bound to. The claim key is the Connection ID.
//
// Only the current Connection binding is claimed. A grant's original Identity is the consent fact it keeps after a
// rebind, and an enrollment's caller Identity is a consent still waiting for its exchange: neither delegates
// anything, and Activate re-checks the enrollment's Identity before binding it.
//
// A bind registers before the row commits and releases afterwards (the incarnation a rebind left, or an unbind
// cleared). A fault between the two leaves a stray or a missing claim, which SyncClaims repairs. Every bind holds
// the read side of syncMu from its register until it has committed or compensated, and a sync holds the write side,
// so a sync never lists the table while a bind is between the two and never sweeps a claim whose row is about to
// commit.
type Claimer struct {
	claims  identityclaims.Claims // nil: claims are off and no call is ever made
	timeout time.Duration
	syncMu  sync.RWMutex
}

// NewClaimer returns a Claimer whose every PolicyService call, including a whole sync, ends after callTimeout.
func NewClaimer(claims identityclaims.Claims, callTimeout time.Duration) *Claimer {
	return &Claimer{claims: claims, timeout: callTimeout}
}

// ClaimsOff is the Claimer that makes no call: binds neither register nor release, and sync does nothing.
func ClaimsOff() *Claimer { return &Claimer{} }

func (c *Claimer) on() bool { return c.claims != nil }

// bind marks the start of a bind and returns its end, which the bind calls once it has committed or compensated.
func (c *Claimer) bind() (end func()) {
	if !c.on() {
		return func() {}
	}
	c.syncMu.RLock()
	return c.syncMu.RUnlock
}

// register claims the incarnation for the Connection. An absent or ineligible Identity is a
// caller refusal. Other faults leave the claim state unknown and fail the bind closed.
func (c *Claimer) register(ctx context.Context, connectionID uuid.UUID, identity auth.Identity) error {
	if !c.on() {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()
	err := c.claims.Register(ctx, identity, connectionID.String())
	switch {
	case err == nil:
		return nil
	case errors.Is(err, identityclaims.ErrIdentityGone):
		return refusedCaller
	case status.Code(err) == codes.FailedPrecondition:
		return refusedOperatorIdentity
	default:
		slog.WarnContext(ctx, "Identity claim could not be registered", "connection", connectionID, "error", err)
		return status.Error(codes.Unavailable, "the Identity could not be claimed for the Connection; try again")
	}
}

// release drops the Connection's claim on the incarnation. It runs after the bind's outcome is decided, so a failure
// cannot undo it: it is logged and the next sync releases the stray claim.
func (c *Claimer) release(ctx context.Context, connectionID uuid.UUID, identity auth.Identity) {
	if !c.on() {
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), c.timeout)
	defer cancel()
	if err := c.claims.Release(ctx, identity.UID, connectionID.String()); err != nil {
		slog.WarnContext(ctx, "Identity claim could not be released; the next sync releases it", "connection", connectionID, "identity", identity, "error", err)
	}
}

// Activation is a Connection bind that Activate began inside a transaction of the caller's. The caller ends it with
// Finish once that transaction has committed or rolled back. Finish on the nil Activation of a failed bind is a no-op.
type Activation struct {
	claimer      *Claimer
	end          func()
	connectionID uuid.UUID
	// registered is the claim this bind made and the commit may not keep; nil when the Connection was already bound
	// to the Identity.
	registered *auth.Identity
	// replaced is the incarnation the Connection was bound to before, to release once the commit stands.
	replaced *auth.Identity
}

// Finish releases the claim the committed bind replaced, or, when it did not commit, the claim it made.
func (a *Activation) Finish(ctx context.Context, committed bool) {
	if a == nil {
		return
	}
	defer a.end()
	switch {
	case committed && a.replaced != nil:
		a.claimer.release(ctx, a.connectionID, *a.replaced)
	case !committed && a.registered != nil:
		a.claimer.release(ctx, a.connectionID, *a.registered)
	}
}

// SyncClaims makes PolicyService's claims on this owner's behalf exactly the Connections bound now: it releases the
// strays a crash left, registers the claims it missed, and reports the Connections whose Identity incarnation is
// gone. It is a no-op when claims are off.
func (s *Store) SyncClaims(ctx context.Context) error {
	c := s.claims
	if !c.on() {
		return nil
	}
	c.syncMu.Lock()
	defer c.syncMu.Unlock()
	ctx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()
	gone, err := c.claims.Sync(ctx, s.boundClaims)
	if err != nil {
		return fmt.Errorf("sync Identity claims: %w", err)
	}
	for _, claim := range gone {
		slog.WarnContext(ctx, "Connection is bound to an Identity incarnation that is gone", "connection", claim.Key, "identity", claim.Identity)
	}
	return nil
}

// RunClaimSync syncs now and then every period until ctx ends. A failed sync is logged and tried again next period;
// meanwhile binds still fail closed on their own claim calls.
func (s *Store) RunClaimSync(ctx context.Context, period time.Duration) {
	if !s.claims.on() {
		return
	}
	ticker := time.NewTicker(period)
	defer ticker.Stop()
	for {
		if err := s.SyncClaims(ctx); err != nil && ctx.Err() == nil {
			slog.WarnContext(ctx, "Identity claim sync failed", "error", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// boundClaims lists the claim every bound Connection holds, read on one snapshot.
func (s *Store) boundClaims(ctx context.Context) ([]identityclaims.Claim, error) {
	var claims []identityclaims.Claim
	err := s.read(ctx, func(tx *sqlcdb.Queries) error {
		rows, err := tx.BoundClaims(ctx)
		if err != nil {
			return err
		}
		for _, row := range rows {
			identity, err := identityFromColumns(row.BoundIdentityName, row.BoundIdentityUID)
			if err != nil {
				return err
			}
			if identity != nil {
				if name, found, err := s.identityUIDs.GetIdentityName(ctx, identity.UID); err == nil && found {
					identity.Name = name
				}
			}
			claims = append(claims, identityclaims.Claim{Identity: *identity, Key: row.ID.String()})
		}
		return nil
	})
	return claims, err
}
