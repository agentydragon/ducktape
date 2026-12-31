package dispatcher

import (
	"context"
	"errors"
	"log/slog"
	"math"
	"time"

	"github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/internal/store"
	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	"github.com/agentydragon/ducktape/agentplane/policy/client/identityclaims"
	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"
	"golang.org/x/sync/semaphore"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// SessionClaims keeps PolicyService's claims on the Identity incarnations that open Sessions execute as, keyed by
// Session ID, so an Identity cannot be deleted while an open Session names it. See store.ListOpenSessionClaims
// for the lifetime of the claim, including after detachment.
//
// The Dispatcher's database transaction cannot include PolicyService, so a claim is registered before the Session
// commits (Bind), released when the commit fails and when the Session loses its claim (Release), and the whole
// set is repaired against the database by Sync. A Service with no SessionClaims makes no claim calls.
type SessionClaims struct {
	Client identityclaims.Claims
	Store  *store.Store
	// Timeout bounds the calls that outlive their caller's context (compensation, release, one sync run).
	Timeout time.Duration
	// Interval is the period between syncs, which repair a crash between register and commit and a missed release.
	Interval time.Duration

	// gate serializes this process's syncs with its binds: a bind holds one unit from before its register until
	// after its commit or compensation, a sync holds all of them. The claim a bind registered can then not be swept
	// by a sync that listed the database before the Session committed, and no register lands between a sync's
	// stream opening and the server taking its fence (the client's documented residual race). It does not cover
	// other Dispatcher replicas: their uncommitted claims can be swept and are re-registered by the next sync.
	gate *semaphore.Weighted
}

const gateUnits = math.MaxInt32

// NewSessionClaims returns SessionClaims over client, listing the open Sessions from queueStore.
func NewSessionClaims(client identityclaims.Claims, queueStore *store.Store, timeout, interval time.Duration) *SessionClaims {
	return &SessionClaims{Client: client, Store: queueStore, Timeout: timeout, Interval: interval, gate: semaphore.NewWeighted(gateUnits)}
}

func authIdentity(identity *identitypb.Identity) auth.Identity {
	return auth.Identity{Name: identity.GetName(), UID: identity.GetUid()}
}

// Bind registers sessionID's claim on identity, then runs commit, which stores the Session. A failed register
// refuses the bind and commits nothing: UNAVAILABLE when PolicyService cannot answer (fail closed), FAILED_PRECONDITION
// when the incarnation is gone or has an OIDC login. A failed commit releases the claim unless the Session exists after all (an exact retry
// that raced this one, or a commit that succeeded but lost its answer); a release that fails is left to Sync.
// Register is idempotent, so a retry of the same session_id neither double-registers nor leaks a claim.
func (c *SessionClaims) Bind(ctx context.Context, identity *identitypb.Identity, sessionID string, commit func(context.Context) (*store.Session, error)) (*store.Session, error) {
	if err := c.gate.Acquire(ctx, 1); err != nil {
		return nil, status.FromContextError(err).Err()
	}
	defer c.gate.Release(1)
	if err := c.Client.Register(ctx, authIdentity(identity), sessionID); err != nil {
		switch {
		case errors.Is(err, identityclaims.ErrIdentityGone):
			return nil, status.Error(codes.FailedPrecondition, "the Identity the Environment runs as no longer exists")
		case errors.Is(err, identityclaims.ErrLoginIdentity):
			return nil, status.Error(codes.FailedPrecondition, identityclaims.ErrLoginIdentity.Error())
		case errors.Is(err, identityclaims.ErrUnavailable):
			return nil, status.Error(codes.Unavailable, "Identity claims are unavailable")
		}
		slog.Error("register Session claim", "session_id", sessionID, "error", err)
		return nil, status.Error(codes.Internal, "Identity claim registration failed")
	}
	session, err := commit(ctx)
	if err != nil {
		c.compensate(ctx, identity, sessionID)
	}
	return session, err
}

func (c *SessionClaims) compensate(ctx context.Context, identity *identitypb.Identity, sessionID string) {
	// The caller's context may be what failed the commit.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), c.Timeout)
	defer cancel()
	if _, err := c.Store.GetSession(ctx, sessionID); !errors.Is(err, store.ErrNotFound) {
		if err != nil {
			slog.Warn("keeping Session claim after a failed commit: cannot tell whether the Session exists", "session_id", sessionID, "error", err)
		}
		return
	}
	if err := c.Client.Release(ctx, identity.GetUid(), sessionID); err != nil {
		slog.Warn("release Session claim after a failed commit; the next sync repairs it", "session_id", sessionID, "error", err)
	}
}

// Release drops the claims of Sessions that are no longer open, after the change that closed them committed. A
// failure is left to Sync: the Sessions are already closed.
func (c *SessionClaims) Release(ctx context.Context, sessions []store.SessionClaim) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), c.Timeout)
	defer cancel()
	for _, session := range sessions {
		if err := c.Client.Release(ctx, session.Identity.GetUid(), session.SessionID); err != nil {
			slog.Warn("release Session claim; the next sync repairs it", "session_id", session.SessionID, "error", err)
		}
	}
}

// Sync makes PolicyService's Session claims exactly the open Sessions in the database.
func (c *SessionClaims) Sync(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, c.Timeout)
	defer cancel()
	if err := c.gate.Acquire(ctx, gateUnits); err != nil {
		return status.FromContextError(err).Err()
	}
	defer c.gate.Release(gateUnits)
	gone, err := c.Client.Sync(ctx, func(ctx context.Context) ([]identityclaims.Claim, error) {
		open, err := c.Store.ListOpenSessionClaims(ctx)
		claims := make([]identityclaims.Claim, 0, len(open))
		for _, session := range open {
			claims = append(claims, identityclaims.Claim{Identity: authIdentity(session.Identity), Key: session.SessionID})
		}
		return claims, err
	})
	if err != nil {
		return err
	}
	for _, claim := range gone {
		slog.Warn("open Session names an Identity incarnation that no longer exists", "session_id", claim.Key, "identity_uid", claim.Identity.UID)
	}
	return nil
}

// Run syncs at startup and every Interval until ctx ends. A failed sync is logged and tried again at the next tick:
// PolicyService being unavailable must not stop the Dispatcher.
func (c *SessionClaims) Run(ctx context.Context) {
	ticker := time.NewTicker(c.Interval)
	defer ticker.Stop()
	for {
		if err := c.Sync(ctx); err != nil && ctx.Err() == nil {
			slog.Warn("Session claim sync failed", "error", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}
