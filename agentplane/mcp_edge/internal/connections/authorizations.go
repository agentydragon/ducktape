package connections

import (
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"time"

	"github.com/agentydragon/ducktape/agentplane/mcp_edge/internal/sqlcdb"

	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	"github.com/google/uuid"
)

// The authorization server's side of a consent: it creates the enrollment, turns an allowed one into an active grant
// at its code exchange, resolves that grant on every bearer admission, and revokes it. Each runs in the authorization
// server's transaction, so its own rows commit or roll back with these.

// Refusal is a check that refused the authorization server: a fixed sentence naming the check, which the
// authorization server tells its client. Any other error these return is a fault.
type Refusal string

func (r Refusal) Error() string { return string(r) }

const (
	refusedReused           Refusal = "authorization correlation was already used; restart with fresh PKCE"
	refusedUnknown          Refusal = "enrollment not found"
	refusedExpired          Refusal = "enrollment expired; restart authorization"
	refusedNotApproved      Refusal = "enrollment was not approved"
	refusedOperator         Refusal = "issuing operator does not match consent"
	refusedClaimed          Refusal = "token exchange already claimed; restart authorization"
	refusedChanged          Refusal = "Connection changed; restart authorization and review it again"
	refusedCaller           Refusal = "Identity is missing or no longer current"
	refusedOperatorIdentity Refusal = "operator Identities cannot be claimed for a Connection"
	refusedGrant            Refusal = "grant is not authorized"
	refusedUnbound          Refusal = "Connection requires an Identity binding"
)

// enrollmentWindow is how long an authorization has for consent, the upstream sign-in and the code exchange.
const enrollmentWindow = 15 * time.Minute

// NewEnrollment is an authorization that asks for consent.
type NewEnrollment struct {
	// ID is also the id of the grant an allowed consent becomes.
	ID               uuid.UUID
	Issuer, ClientID string
	// ClientName is the name the client gives itself, if any.
	ClientName                 *string
	RedirectURI, CodeChallenge string
	// UpstreamURL is where an allowed consent sends the browser next.
	UpstreamURL string
}

// CreateEnrollment records the enrollment and returns the handle its consent URL carries and when it expires. An
// enrollment of the client, redirect URI and code challenge of an earlier one is refused.
func (s *Store) CreateEnrollment(ctx context.Context, tx sqlcdb.Tx, e NewEnrollment) (handle string, expiresAt time.Time, err error) {
	handle, expiresAt = rand.Text(), now().Add(enrollmentWindow)
	_, err = tx.CreateEnrollment(ctx, sqlcdb.CreateEnrollmentParams{
		ID: e.ID, HandleHash: digest(handle), Issuer: e.Issuer, ClientID: e.ClientID, ClientName: e.ClientName,
		RedirectURI: e.RedirectURI, CodeChallenge: e.CodeChallenge, UpstreamURL: e.UpstreamURL, ExpiresAt: expiresAt,
	})
	if errors.Is(err, sql.ErrNoRows) {
		return "", time.Time{}, refusedReused
	}
	return handle, expiresAt, err
}

// Activate turns the allowed enrollment into the active grant of the same id, once: it creates the Connection the
// consent named, or replaces the authority of the one it reconnects, and claims the enrollment so it issues no
// second grant. The consent must be live, decided by the approver, and its exact Identity must still be live.
//
// With claims on, the bound Identity is claimed before the row is written. On success the caller must call Finish on
// the returned Activation once its transaction has committed or rolled back; on error Activate has compensated and
// the Activation is nil.
func (s *Store) Activate(ctx context.Context, tx sqlcdb.Tx, id uuid.UUID, approver Operator) (*Activation, error) {
	a := &Activation{claimer: s.claims, end: s.claims.bind()}
	if err := s.activate(ctx, tx, id, approver, a); err != nil {
		a.Finish(ctx, false)
		return nil, err
	}
	return a, nil
}

func (s *Store) activate(ctx context.Context, tx sqlcdb.Tx, id uuid.UUID, approver Operator, a *Activation) error {
	row, rowErr := tx.LockEnrollment(ctx, id)
	e, err := s.enrollmentFromRow(ctx, row, rowErr)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return refusedUnknown
	case err != nil:
		return err
	case !e.expiresAt.After(time.Now()):
		return refusedExpired
	case e.verdict == nil || *e.verdict != verdictAllow || e.allowed == nil:
		return refusedNotApproved
	case e.operator == nil || *e.operator != approver:
		return refusedOperator
	case e.claimedAt != nil:
		return refusedClaimed
	case e.allowed.identity == nil:
		return refusedCaller
	}
	live, err := s.liveIdentity(ctx, *e.allowed.identity)
	if err != nil {
		return err
	}
	if !live {
		return refusedCaller
	}
	activatedAt := now()
	g := grant{
		id: id, identity: e.allowed.identity, issuer: e.issuer, clientID: e.clientID, status: grantActive,
		createdAt: activatedAt, activatedAt: &activatedAt,
	}
	switch allowed := e.allowed.connection.(type) {
	case reconnection:
		_, err = changeConnection(ctx, tx, allowed.id, func(tx sqlcdb.Tx, c *connection) (bool, error) {
			if c.version != allowed.expectedVersion {
				return false, refusedChanged
			}
			a.connectionID = c.id
			if c.boundIdentity == nil || c.boundIdentity.UID != g.identity.UID {
				if err := s.claims.register(ctx, c.id, *g.identity); err != nil {
					return false, err
				}
				a.registered, a.replaced = g.identity, c.boundIdentity
			}
			if err := tx.RevokeConnectionGrants(ctx, c.id, string(grantRevoked), &activatedAt); err != nil {
				return false, err
			}
			g.connectionID, g.revision = c.id, 1
			if len(c.grants) > 0 {
				g.revision = c.grants[len(c.grants)-1].revision + 1
			}
			c.boundIdentity = g.identity
			return true, insertGrant(ctx, tx, g)
		})
	case newConnection:
		g.connectionID, g.revision = uuid.New(), 1
		a.connectionID = g.connectionID
		if err = s.claims.register(ctx, g.connectionID, *g.identity); err != nil {
			return err
		}
		a.registered = g.identity
		err = createConnection(ctx, tx, g, allowed.displayName)
	}
	if err != nil {
		return err
	}
	return tx.ClaimExchange(ctx, id, &activatedAt)
}

// createConnection creates the Connection of the grant, bound to the grant's Identity, with the grant as its first.
func createConnection(ctx context.Context, tx sqlcdb.Tx, g grant, displayName string) error {
	if g.identity == nil {
		return refusedCaller
	}
	uid, err := parseIdentityUID(*g.identity)
	if err != nil {
		return err
	}
	if err := tx.CreateConnection(ctx, sqlcdb.CreateConnectionParams{
		ID: g.connectionID, DisplayName: displayName, BoundIdentityUID: &uid, CreatedAt: g.createdAt,
	}); err != nil {
		return err
	}
	if err := insertGrant(ctx, tx, g); err != nil {
		return err
	}
	return tx.Notify(ctx, UpdatesChannel)
}

// insertGrant stores a grant active, in a transaction that is never retried.
func insertGrant(ctx context.Context, tx sqlcdb.Tx, g grant) error {
	if g.identity == nil {
		return refusedCaller
	}
	uid, err := parseIdentityUID(*g.identity)
	if err != nil {
		return err
	}
	// The consent-time Identity is stored by UID alone; its name is
	// resolved for display from the live view when needed.
	return tx.CreateGrant(ctx, sqlcdb.CreateGrantParams{
		ID: g.id, ConnectionID: g.connectionID, Revision: g.revision,
		OriginalIdentityUID: &uid, Issuer: g.issuer, ClientID: g.clientID, Status: string(g.status),
		CreatedAt: g.createdAt, ActivatedAt: g.activatedAt,
	})
}

// ResolvedGrant is a live OAuth grant and the exact Connection Identity it currently delegates.
type ResolvedGrant struct {
	ConnectionID uuid.UUID
	GrantID      uuid.UUID
	Identity     auth.Identity
}

// ResolveGrant resolves an active OAuth grant to its Connection's live Identity.
func (s *Store) ResolveGrant(ctx context.Context, tx sqlcdb.Tx, id uuid.UUID, issuer, clientID string) (ResolvedGrant, error) {
	row, err := tx.ResolveGrant(ctx, id)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return ResolvedGrant{}, refusedGrant
	case err != nil:
		return ResolvedGrant{}, err
	case grantStatus(row.Status) != grantActive || row.Issuer != issuer || row.ClientID != clientID:
		return ResolvedGrant{}, refusedGrant
	case row.BoundIdentityUID == nil:
		return ResolvedGrant{}, refusedUnbound
	}
	identity, err := identityFromColumns(row.BoundIdentityName, row.BoundIdentityUID)
	if err != nil {
		return ResolvedGrant{}, err
	}
	live, err := s.liveIdentity(ctx, *identity)
	if err != nil {
		return ResolvedGrant{}, err
	}
	if !live {
		return ResolvedGrant{}, refusedCaller
	}
	// Display name only; the UID already proved liveness.
	if name, found, err := s.identityUIDs.GetIdentityName(ctx, identity.UID); err == nil && found {
		identity.Name = name
	}
	return ResolvedGrant{ConnectionID: row.ConnectionID, GrantID: id, Identity: *identity}, nil
}

// RevokeGrant revokes the grant unless it is revoked already; its Connection keeps its bound caller and its other
// grants. An unknown grant is no error.
func (s *Store) RevokeGrant(ctx context.Context, tx sqlcdb.Tx, id uuid.UUID) error {
	connectionID, err := tx.GrantConnection(ctx, id)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return nil
	case err != nil:
		return err
	}
	_, err = changeConnection(ctx, tx, connectionID, func(tx sqlcdb.Tx, c *connection) (bool, error) {
		for _, g := range c.grants {
			if g.id == id && g.status != grantRevoked {
				at := now()
				err := tx.RevokeGrant(ctx, id, string(grantRevoked), &at)
				return true, err
			}
		}
		return false, nil
	})
	return err
}
