package linkage

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"log/slog"
	"maps"
	"slices"
	"time"

	"github.com/agentydragon/ducktape/agentplane/action_service/actionconfig"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/sqlcdb"

	"github.com/google/uuid"
	"github.com/sethvargo/go-retry"
	"golang.org/x/oauth2"
)

const (
	// refreshSkew is how long before its expiry a token is refreshed.
	refreshSkew = time.Minute
	// claimTTL is how long a replica's claim on a token keeps the other replicas from refreshing it.
	claimTTL = 30 * time.Second
	// sweepInterval is how often Run refreshes the tokens that are due.
	sweepInterval = 30 * time.Second
	// sweepLock is the PostgreSQL advisory lock a sweep holds, the Python service's too: "AGPMCREF".
	sweepLock int64 = 0x4147504D43524546
	// firstRetryDelay and maxRetryDelay pace the retries of a refresh that may pass: doubling from the first.
	firstRetryDelay = 30 * time.Second
	maxRetryDelay   = 15 * time.Minute
)

// Token is what the server's linkage holds now, refreshed first when it is due; nil when no account is linked to it.
// A refresh that fails is recorded on the linkage, not returned.
func (a *Authority) Token(ctx context.Context, serverID string) (*Token, error) {
	server, err := a.server(serverID)
	if err != nil {
		return nil, err
	}
	if err := a.refreshIfDue(ctx, server); err != nil {
		return nil, err
	}
	row, err := sqlcdb.New(a.db).AccessToken(ctx, serverID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	token := Token{AccessToken: row.AccessToken, ExpiresAt: row.ExpiresAt}
	if token.RefreshFailure, err = parseAction(row.RefreshFailureAction); err != nil {
		return nil, err
	}
	return &token, nil
}

// Run refreshes the tokens that are due every sweepInterval until ctx ends, on one replica at a time: the one that
// holds the sweep's advisory lock. A token is also refreshed when Token reads it.
func (a *Authority) Run(ctx context.Context) {
	sweeps := time.NewTicker(sweepInterval)
	defer sweeps.Stop()
	for {
		if err := a.sweep(ctx); err != nil && ctx.Err() == nil {
			slog.WarnContext(ctx, "MCP OAuth refresh sweep failed; retrying next sweep", "error", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-sweeps.C:
		}
	}
}

func (a *Authority) sweep(ctx context.Context) (err error) {
	// The lock is the session's: it is taken and released on one connection.
	conn, err := a.db.Conn(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()
	q := sqlcdb.New(conn)
	locked, err := q.TryLockSweep(ctx, sweepLock)
	if err != nil || !locked {
		return err
	}
	defer func() {
		if unlockErr := q.UnlockSweep(context.WithoutCancel(ctx), sweepLock); unlockErr != nil {
			// The session would keep the lock in the pool: discard the connection, which ends the session.
			_ = conn.Raw(func(any) error { return driver.ErrBadConn })
			err = errors.Join(err, unlockErr)
		}
	}()
	for _, serverID := range slices.Sorted(maps.Keys(a.servers)) {
		if err := a.refreshIfDue(ctx, a.servers[serverID]); err != nil {
			return err
		}
	}
	return nil
}

// claim is a replica's claim on a token it refreshes.
type claim struct {
	id, stateID uuid.UUID
	// revision and refreshToken are the token's when claimed: a relink meanwhile replaces them, and the refresh
	// is then dropped.
	revision      int32
	refreshToken  string
	tokenEndpoint *string
}

// refreshIfDue refreshes the server's token when it is due and no replica holds a claim on it, and records the
// outcome. A token is due within refreshSkew of its expiry, unless the provider refused its last refresh or the next
// retry is not due yet. A token without an expiry is never refreshed. It fails only when the database does.
func (a *Authority) refreshIfDue(ctx context.Context, server *actionconfig.McpServer) error {
	at := now()
	row, err := sqlcdb.New(a.db).ClaimRefresh(ctx, sqlcdb.ClaimRefreshParams{
		ServerID:              server.GetServerId(),
		RefreshClaimID:        new(uuid.New()),
		RefreshRetryAt:        &at,
		RefreshClaimExpiresAt: new(at.Add(claimTTL)),
		ExpiresAt:             new(at.Add(refreshSkew)),
		RefreshFailureAction:  new(string(RefreshRetrying)),
	})
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if row.RefreshToken == nil || row.RefreshClaimID == nil {
		return errors.New("incomplete refresh claim")
	}
	c := claim{id: *row.RefreshClaimID, stateID: row.ID, revision: row.TokenRevision, refreshToken: *row.RefreshToken, tokenEndpoint: row.TokenEndpoint}
	// A refresh token may be spent once the request is sent: the outcome is stored even when the caller stops
	// waiting.
	ctx = context.WithoutCancel(ctx)
	token, err := a.refresh(ctx, server, c)
	var failure *tokenError
	if errors.As(err, &failure) {
		return a.storeFailure(ctx, server, c, failure)
	}
	if err != nil {
		return err
	}
	return a.storeRefreshed(ctx, c, token)
}

func (a *Authority) refresh(ctx context.Context, server *actionconfig.McpServer, c claim) (*oauth2.Token, error) {
	if c.tokenEndpoint == nil {
		return nil, &tokenError{action: RefreshReconnect, message: "no token endpoint was discovered for this server"}
	}
	return a.requestToken(ctx, "refresh", server, *c.tokenEndpoint,
		func(ctx context.Context, config *oauth2.Config) (*oauth2.Token, error) {
			return config.TokenSource(ctx, &oauth2.Token{RefreshToken: c.refreshToken}).Token()
		})
}

// storeRefreshed replaces the claimed token with the refreshed one, unless the claim was lost meanwhile.
func (a *Authority) storeRefreshed(ctx context.Context, c claim, token *oauth2.Token) error {
	return a.transaction(ctx, func(tx *sql.Tx) error {
		stored, err := sqlcdb.New(tx).SaveRefresh(ctx, sqlcdb.SaveRefreshParams{
			ID:             c.stateID,
			RefreshClaimID: &c.id,
			TokenRevision:  c.revision,
			RefreshToken:   &c.refreshToken,
			AccessToken:    token.AccessToken,
			RefreshToken_2: refreshToken(token),
			ExpiresAt:      expiry(token),
		})
		if err != nil || stored == 0 {
			return err
		}
		return notify(ctx, tx)
	})
}

// storeFailure records the failed refresh on the claimed token, unless the claim was lost meanwhile: what the
// provider answered, and when to try again unless the account must be linked again.
func (a *Authority) storeFailure(ctx context.Context, server *actionconfig.McpServer, c claim, failure *tokenError) error {
	stored := false
	err := a.transaction(ctx, func(tx *sql.Tx) error {
		failures, err := sqlcdb.New(tx).LockFailureCount(ctx, sqlcdb.LockFailureCountParams{ID: c.stateID, RefreshClaimID: &c.id})
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		failures++
		var retryAt *time.Time
		if failure.action == RefreshRetrying {
			retryAt = new(now().Add(retryDelay(int(failures))))
		}
		if err := sqlcdb.New(tx).RecordFailure(ctx, sqlcdb.RecordFailureParams{
			ID:                   c.stateID,
			RefreshFailureCount:  failures,
			RefreshFailureAction: new(string(failure.action)),
			RefreshFailureError:  &failure.message,
			RefreshRetryAt:       retryAt,
		}); err != nil {
			return err
		}
		stored = true
		return notify(ctx, tx)
	})
	if stored && err == nil {
		slog.WarnContext(ctx, "MCP OAuth token refresh failed", "server", server.GetServerId(), "action", failure.action,
			"error", failure.message)
	}
	return err
}

// retryDelay is how long after its attempts-th failure a refresh that may pass is tried again.
func retryDelay(attempts int) time.Duration {
	if attempts <= 0 {
		return 0
	}
	backoff := retry.WithCappedDuration(maxRetryDelay, retry.NewExponential(firstRetryDelay))
	delay, _ := backoff(uint64(attempts - 1))
	return delay
}
