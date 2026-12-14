// Package connections is the authority over external Connections: MCP clients outside the cluster that act on
// Actions as an Identity, each through a consented OAuth grant, and the operator consent (an enrollment) that
// precedes a grant. It owns the tables `external_connection`, `external_connection_grant` and
// `connection_enrollment`, and serves `agentplane.mcp_edge.ConnectionService` to operators.
//
// The Action Service's core neither imports it nor rechecks a grant: the MCP edge resolves each grant and delegates
// the Connection's exact Identity incarnation, so unbinding or rebinding changes what its tokens do next.
package connections

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	"github.com/agentydragon/ducktape/agentplane/postgres"
	"github.com/google/uuid"
	"github.com/lib/pq"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// UpdatesChannel is notified, with no payload, by every commit that changes a Connection or one of its grants. The
// rows stay the authority: a woken reader reads them again.
const UpdatesChannel = "agentplane_connection_updates"

// IdentityCatalog is the current live view of Identities the operator may bind to Connections.
type IdentityCatalog interface {
	LookupUID(string) (auth.Identity, bool, error)
	// ConnectionIdentities returns the live Identities in name order, and whether the view is current: none when it is not.
	ConnectionIdentities() ([]auth.Identity, bool)
}

// Store reads and writes the Connections, their grants and the enrollments in PostgreSQL. Every write is one
// transaction; one that changes a Connection or a grant notifies UpdatesChannel in it.
type Store struct {
	db           *sql.DB
	identities   IdentityCatalog
	identityUIDs auth.IdentityUIDReader
	claims       *Claimer
}

func NewStore(db *sql.DB, identities IdentityCatalog, identityUIDs auth.IdentityUIDReader, claims *Claimer) *Store {
	return &Store{db: db, identities: identities, identityUIDs: identityUIDs, claims: claims}
}

func (s *Store) liveIdentity(ctx context.Context, identity auth.Identity) (bool, error) {
	if _, err := parseIdentityUID(identity); err != nil || identity.Name == "" {
		return false, nil
	}
	uid, found, err := s.identityUIDs.GetIdentityUID(ctx, identity.Name)
	if err != nil {
		return false, err
	}
	return found && uid != "" && uid == identity.UID, nil
}

// Resolve the selected UID from a current catalog, then recheck liveness
// against the authoritative Identity reader before storing consent or a rebind.
func (s *Store) selectableIdentity(ctx context.Context, requested auth.Identity) (auth.Identity, bool, error) {
	candidate, found, err := s.identities.LookupUID(requested.UID)
	if err != nil || !found || candidate.UID != requested.UID || (requested.Name != "" && requested.Name != candidate.Name) {
		return auth.Identity{}, false, nil
	}
	live, err := s.liveIdentity(ctx, candidate)
	return candidate, live, err
}

type grantStatus string

const (
	grantPending grantStatus = "pending"
	grantActive  grantStatus = "active"
	grantRevoked grantStatus = "revoked"
)

// grant is one consented OAuth authorization of a Connection. Only its status changes.
type grant struct {
	id, connectionID       uuid.UUID
	revision               int32
	identity               *auth.Identity
	issuer, clientID       string
	status                 grantStatus
	createdAt              time.Time
	activatedAt, revokedAt *time.Time
}

// connection is a Connection with every grant it has had, oldest revision first.
type connection struct {
	id                   uuid.UUID
	displayName          string
	version              int64
	createdAt, updatedAt time.Time
	grants               []grant
	boundIdentity        *auth.Identity
}

// position is a Connection's place in the oldest-first order.
type position struct {
	createdAt time.Time
	id        uuid.UUID
}

func (c connection) position() position { return position{createdAt: c.createdAt, id: c.id} }

// errStored is a stored row no message can show: a fault of the service, not of the caller.
var errStored = errors.New("stored Connection cannot be shown")

var (
	errConnectionNotFound = status.Error(codes.NotFound, "Connection not found")
	errVersionChanged     = status.Error(codes.Aborted, "Connection version changed")
)

// now is the time a write records: PostgreSQL keeps microseconds, so a value read back equals the one written.
func now() time.Time { return time.Now().UTC().Truncate(time.Microsecond) }

func (s *Store) transaction(ctx context.Context, f func(*sql.Tx) error) error {
	return postgres.Transaction(ctx, s.db, sql.TxOptions{}, f)
}

// read runs f on one snapshot, so a Connection and its grants agree.
func (s *Store) read(ctx context.Context, f func(*sql.Tx) error) error {
	return postgres.ReadTransaction(ctx, s.db, postgres.SnapshotOptions(), f)
}

func parseIdentityUID(identity auth.Identity) (uuid.UUID, error) {
	uid, err := uuid.Parse(identity.UID)
	if err != nil || uid.String() != identity.UID {
		return uuid.Nil, errors.New("Identity UID must be a canonical UUID")
	}
	return uid, nil
}

func identityFromColumns(name *string, uid *uuid.UUID) (*auth.Identity, error) {
	if name == nil && uid == nil {
		return nil, nil
	}
	if name == nil || *name == "" || uid == nil {
		return nil, fmt.Errorf("%w: incomplete Identity reference", errStored)
	}
	return &auth.Identity{Name: *name, UID: uid.String()}, nil
}

const connectionColumns = `id, display_name, version, created_at, updated_at, bound_identity_name, bound_identity_uid`

func scanConnections(ctx context.Context, tx *sql.Tx, query string, args ...any) ([]connection, error) {
	rows, err := tx.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var connections []connection
	for rows.Next() {
		var c connection
		var boundIdentityName *string
		var boundIdentityUID *uuid.UUID
		if err := rows.Scan(&c.id, &c.displayName, &c.version, &c.createdAt, &c.updatedAt, &boundIdentityName, &boundIdentityUID); err != nil {
			return nil, err
		}
		identity, err := identityFromColumns(boundIdentityName, boundIdentityUID)
		if err != nil {
			return nil, err
		}
		c.boundIdentity = identity
		connections = append(connections, c)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return connections, attachGrants(ctx, tx, connections)
}

// attachGrants reads the grants of the connections into them.
func attachGrants(ctx context.Context, tx *sql.Tx, connections []connection) error {
	if len(connections) == 0 {
		return nil
	}
	ids := make([]uuid.UUID, len(connections))
	index := make(map[uuid.UUID]int, len(connections))
	for i, c := range connections {
		ids[i] = c.id
		index[c.id] = i
	}
	rows, err := tx.QueryContext(ctx, `
		SELECT id, connection_id, revision, original_identity_name, original_identity_uid, issuer, client_id, status, created_at,
			activated_at, revoked_at
		FROM external_connection_grant WHERE connection_id = ANY($1::uuid[]) ORDER BY revision`, pq.Array(ids))
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var g grant
		var identityName *string
		var identityUID *uuid.UUID
		if err := rows.Scan(
			&g.id, &g.connectionID, &g.revision, &identityName, &identityUID, &g.issuer, &g.clientID, &g.status, &g.createdAt,
			&g.activatedAt, &g.revokedAt,
		); err != nil {
			return err
		}
		identity, err := identityFromColumns(identityName, identityUID)
		if err != nil {
			return err
		}
		g.identity = identity
		owner := &connections[index[g.connectionID]]
		owner.grants = append(owner.grants, g)
	}
	return rows.Err()
}

// list returns the Connections oldest first: those after `after` when it is set, and at most limit of them when
// limit is positive.
func (s *Store) list(ctx context.Context, after *position, limit int) ([]connection, error) {
	query, args := `SELECT `+connectionColumns+` FROM external_connection`, []any{}
	if after != nil {
		query += ` WHERE (created_at, id) > ($1, $2)`
		args = append(args, after.createdAt, after.id)
	}
	query += ` ORDER BY created_at, id`
	if limit > 0 {
		query += fmt.Sprintf(` LIMIT %d`, limit)
	}
	var connections []connection
	err := s.read(ctx, func(tx *sql.Tx) error {
		var err error
		connections, err = scanConnections(ctx, tx, query, args...)
		return err
	})
	return connections, err
}

func (s *Store) get(ctx context.Context, id uuid.UUID) (connection, error) {
	var found []connection
	err := s.read(ctx, func(tx *sql.Tx) error {
		var err error
		found, err = scanConnections(ctx, tx, `SELECT `+connectionColumns+` FROM external_connection WHERE id = $1`, id)
		return err
	})
	if err != nil {
		return connection{}, err
	}
	if len(found) == 0 {
		return connection{}, errConnectionNotFound
	}
	return found[0], nil
}

// versions is the version of every Connection.
func (s *Store) versions(ctx context.Context) (map[uuid.UUID]int64, error) {
	return postgres.QueryVersions(ctx, s.db, `SELECT id, version FROM external_connection`)
}

// find returns the Connections among ids, in no particular order.
func (s *Store) find(ctx context.Context, ids []uuid.UUID) ([]connection, error) {
	var connections []connection
	err := s.read(ctx, func(tx *sql.Tx) error {
		var err error
		connections, err = scanConnections(ctx, tx,
			`SELECT `+connectionColumns+` FROM external_connection WHERE id = ANY($1::uuid[])`, pq.Array(ids))
		return err
	})
	return connections, err
}

// change runs changeConnection in a transaction of its own.
func (s *Store) change(ctx context.Context, id uuid.UUID, f func(*sql.Tx, *connection) (bool, error)) (connection, error) {
	var changed connection
	err := s.transaction(ctx, func(tx *sql.Tx) error {
		var err error
		changed, err = changeConnection(ctx, tx, id, f)
		return err
	})
	return changed, err
}

// changeConnection locks the Connection, lets f change it, and writes it back and notifies UpdatesChannel when f
// reports that it did. A Connection's grants are changed only under its lock.
func changeConnection(
	ctx context.Context, tx *sql.Tx, id uuid.UUID, f func(*sql.Tx, *connection) (bool, error),
) (connection, error) {
	found, err := scanConnections(ctx, tx, `SELECT `+connectionColumns+` FROM external_connection WHERE id = $1 FOR UPDATE`, id)
	if err != nil {
		return connection{}, err
	}
	if len(found) == 0 {
		return connection{}, errConnectionNotFound
	}
	changed := found[0]
	wrote, err := f(tx, &changed)
	if err != nil || !wrote {
		return changed, err
	}
	changed.version++
	changed.updatedAt = now()
	// NULL while the Connection is unbound.
	var boundName, boundUID any
	if changed.boundIdentity != nil {
		uid, err := parseIdentityUID(*changed.boundIdentity)
		if err != nil {
			return changed, err
		}
		boundName, boundUID = changed.boundIdentity.Name, uid
	}
	if _, err := tx.ExecContext(ctx, `
		UPDATE external_connection SET display_name = $2, bound_identity_name = $3, bound_identity_uid = $4,
			version = $5, updated_at = $6 WHERE id = $1`,
		changed.id, changed.displayName, boundName, boundUID, changed.version, changed.updatedAt); err != nil {
		return changed, err
	}
	return changed, notify(ctx, tx)
}

// notify wakes the readers of UpdatesChannel when tx commits.
func notify(ctx context.Context, tx *sql.Tx) error {
	return postgres.Notify(ctx, tx, UpdatesChannel, "")
}

func requireVersion(c *connection, expected int64) error {
	if c.version != expected {
		return errVersionChanged
	}
	return nil
}

func (s *Store) rename(ctx context.Context, id uuid.UUID, expectedVersion int64, name string) (connection, error) {
	return s.change(ctx, id, func(_ *sql.Tx, c *connection) (bool, error) {
		if err := requireVersion(c, expectedVersion); err != nil {
			return false, err
		}
		c.displayName = name
		return true, nil
	})
}

// rebind retargets the Connection's active grant to an exact live Identity. The grants keep the original consent facts.
// The new incarnation is claimed before the row commits; the one the Connection left is released after.
func (s *Store) rebind(ctx context.Context, id uuid.UUID, expectedVersion int64, identity auth.Identity) (connection, error) {
	defer s.claims.bind()()
	var registered, replaced *auth.Identity
	c, err := s.change(ctx, id, func(_ *sql.Tx, c *connection) (bool, error) {
		if err := requireVersion(c, expectedVersion); err != nil {
			return false, err
		}
		if !slices.ContainsFunc(c.grants, func(g grant) bool { return g.status == grantActive }) {
			return false, status.Error(codes.FailedPrecondition, "the Connection has no active grant")
		}
		identity, live, err := s.selectableIdentity(ctx, identity)
		if err != nil {
			return false, err
		}
		if !live {
			return false, status.Error(codes.FailedPrecondition, refusedCaller.Error())
		}
		if c.boundIdentity != nil && *c.boundIdentity == identity {
			return false, nil
		}
		if err := s.claims.register(ctx, id, identity); err != nil {
			if errors.Is(err, refusedCaller) {
				return false, status.Error(codes.FailedPrecondition, refusedCaller.Error())
			}
			return false, err
		}
		registered, replaced = &identity, c.boundIdentity
		c.boundIdentity = &identity
		return true, nil
	})
	switch {
	case err != nil && registered != nil:
		s.claims.release(ctx, id, *registered)
	case err == nil && replaced != nil:
		s.claims.release(ctx, id, *replaced)
	}
	return c, err
}

// unbind revokes every grant of the Connection and clears its bound caller. A Connection whose grants are all
// revoked already is answered as it is, whatever version was expected.
func (s *Store) unbind(ctx context.Context, id uuid.UUID, expectedVersion int64) (connection, error) {
	defer s.claims.bind()()
	var released *auth.Identity
	c, err := s.change(ctx, id, func(tx *sql.Tx, c *connection) (bool, error) {
		if !slices.ContainsFunc(c.grants, func(g grant) bool { return g.status != grantRevoked }) {
			return false, nil
		}
		if err := requireVersion(c, expectedVersion); err != nil {
			return false, err
		}
		revokedAt := now()
		for i := range c.grants {
			if c.grants[i].status != grantRevoked {
				c.grants[i].status, c.grants[i].revokedAt = grantRevoked, &revokedAt
			}
		}
		released, c.boundIdentity = c.boundIdentity, nil
		_, err := tx.ExecContext(ctx, `
			UPDATE external_connection_grant SET status = $2, revoked_at = $3 WHERE connection_id = $1 AND status <> $2`,
			c.id, grantRevoked, revokedAt)
		return true, err
	})
	if err == nil && released != nil {
		s.claims.release(ctx, id, *released)
	}
	return c, err
}
