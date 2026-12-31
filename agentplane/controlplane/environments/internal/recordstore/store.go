// Package recordstore is the Environments database. Its rows are the Environment records of the controller's namespace.
package recordstore

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/sqlcdb"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/environmentapi"
	"github.com/agentydragon/ducktape/agentplane/postgres"
	"github.com/agentydragon/ducktape/agentplane/postgres/migrate"
	"github.com/agentydragon/ducktape/agentplane/postgres/wakeups"
	"github.com/google/uuid"
	"k8s.io/apimachinery/pkg/types"
)

// Channel is notified, in the committing transaction, with the "namespace/name" key of every changed row.
const Channel = "environment_record_changes"

const volumeChannel = "environment_volume_changes"

var ErrNotFound = errors.New("Environment not found")

// Store is an open connection pool on the migrated database.
type Store struct {
	db          *sql.DB
	queries     *sqlcdb.Queries
	databaseURL string
	// changes follows Channel once Listen ran.
	changes *wakeups.Hub
}

// Open applies the migrations, then opens a pool of at most maxConnections and verifies it. A failing migration or
// an unreachable database is an error: the process must not run against a partially initialized schema.
func Open(ctx context.Context, databaseURL string, maxConnections int) (*Store, error) {
	if err := migrate.Run(ctx, databaseURL, Up); err != nil {
		return nil, fmt.Errorf("migrate Environments database: %w", err)
	}
	db, err := postgres.Open(ctx, databaseURL, maxConnections, maxConnections/2)
	if err != nil {
		return nil, fmt.Errorf("Environments PostgreSQL unavailable: %w", err)
	}
	return &Store{db: db, queries: sqlcdb.New(db), databaseURL: databaseURL}, nil
}

func (s *Store) transaction(ctx context.Context, f func(*sql.Tx, *sqlcdb.Queries) error) error {
	return postgres.Transaction(ctx, s.db, sql.TxOptions{}, func(tx *sql.Tx) error {
		return f(tx, s.queries.WithTx(tx))
	})
}

// Listen starts following the record and volume channels. It returns once the
// LISTEN connection is up; the connection reconnects by itself, and every reconnect wakes the subscribers.
func (s *Store) Listen(ctx context.Context) error {
	if s.changes != nil {
		return errors.New("Environment record store is already listening")
	}
	hub, err := wakeups.Listen(ctx, s.databaseURL, Channel, volumeChannel)
	if err != nil {
		return fmt.Errorf("listen to Environment record changes: %w", err)
	}
	s.changes = hub
	return nil
}

// SubscribeVolumes queues changed volume IDs and signals gaps in the notification stream.
func (s *Store) SubscribeVolumes(changed func(string)) (<-chan struct{}, func(), error) {
	if s.changes == nil {
		return nil, nil, errors.New("Environment record store is not listening")
	}
	return s.changes.SubscribePayload(volumeChannel, changed)
}

// SubscribeName returns a signal that holds a pending wakeup after the named row changed or the LISTEN connection
// was re-established, and the function that ends the subscription. The reader re-reads on the signal.
func (s *Store) SubscribeName(name types.NamespacedName) (<-chan struct{}, func(), error) {
	if s.changes == nil {
		return nil, nil, errors.New("Environment record store is not listening")
	}
	return s.changes.SubscribeKey(Channel, key(name.Namespace, name.Name))
}

// Subscribe returns a signal that holds a pending wakeup after any row change or a change of the LISTEN connection,
// and the function that ends the subscription.
func (s *Store) Subscribe() (<-chan struct{}, func(), error) {
	if s.changes == nil {
		return nil, nil, errors.New("Environment record store is not listening")
	}
	return s.changes.Subscribe(Channel)
}

// SubscribeNames calls changed, synchronously and without dropping any, with the name of every changed row; changed
// must return promptly. A connection gap loses names: reconnected signals connection changes.
func (s *Store) SubscribeNames(changed func(types.NamespacedName)) (reconnected <-chan struct{}, stop func(), err error) {
	if s.changes == nil {
		return nil, nil, errors.New("Environment record store is not listening")
	}
	return s.changes.SubscribePayload(Channel, func(payload string) {
		namespace, name, found := strings.Cut(payload, "/")
		if !found {
			slog.Error("ignore an Environment record change without a namespace", "payload", payload)
			return
		}
		changed(types.NamespacedName{Namespace: namespace, Name: name})
	})
}

// Generation changes each time the LISTEN connection drops or is re-established.
func (s *Store) Generation() uint64 { return s.changes.Generation() }

// Ready reports whether no change notice is being lost: a round trip on the LISTEN connection succeeds.
func (s *Store) Ready() error {
	if s.changes == nil {
		return errors.New("Environment record store is not listening")
	}
	return s.changes.Ping()
}

// Close releases the pool and the listener.
func (s *Store) Close() error {
	var listenerErr error
	if s.changes != nil {
		listenerErr = s.changes.Close()
	}
	return errors.Join(listenerErr, s.db.Close())
}

// Get returns the recorded Environment with this name, or ErrNotFound.
func (s *Store) Get(ctx context.Context, name types.NamespacedName) (*environmentapi.Environment, error) {
	return s.readOne(ctx, sqlcdb.ReadEnvironmentsParams{Namespace: name.Namespace, ExactName: &name.Name})
}

// readEnvironment reads within a transaction that holds the Environment's row lock, which every writer takes first.
func readEnvironment(ctx context.Context, q *sqlcdb.Queries, name types.NamespacedName) (*environmentapi.Environment, error) {
	return readOne(ctx, q, sqlcdb.ReadEnvironmentsParams{Namespace: name.Namespace, ExactName: &name.Name})
}

// GetByUID resolves an exact incarnation in one snapshot. Alternate UUID spellings
// do not match the canonical UID exposed by the service.
func (s *Store) GetByUID(ctx context.Context, namespace, uid string) (*environmentapi.Environment, error) {
	id, err := uuid.Parse(uid)
	if err != nil || id.String() != uid {
		return nil, ErrNotFound
	}
	return s.readOne(ctx, sqlcdb.ReadEnvironmentsParams{Namespace: namespace, ExactUID: &id})
}

func (s *Store) readOne(ctx context.Context, params sqlcdb.ReadEnvironmentsParams) (environment *environmentapi.Environment, err error) {
	return environment, s.snapshot(ctx, func(q *sqlcdb.Queries) error {
		environment, err = readOne(ctx, q, params)
		return err
	})
}

func readOne(ctx context.Context, q *sqlcdb.Queries, params sqlcdb.ReadEnvironmentsParams) (*environmentapi.Environment, error) {
	environments, err := readEnvironments(ctx, q, params)
	if err != nil {
		return nil, err
	}
	if len(environments) == 0 {
		return nil, ErrNotFound
	}
	return &environments[0], nil
}

// snapshot reads in one repeatable-read snapshot, so an Environment's rows in several tables agree.
func (s *Store) snapshot(ctx context.Context, f func(*sqlcdb.Queries) error) error {
	return postgres.Transaction(ctx, s.db, sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true}, func(tx *sql.Tx) error {
		return f(s.queries.WithTx(tx))
	})
}

func readEnvironments(ctx context.Context, q *sqlcdb.Queries, params sqlcdb.ReadEnvironmentsParams) ([]environmentapi.Environment, error) {
	rows, err := q.ReadEnvironments(ctx, params)
	if err != nil || len(rows) == 0 {
		return nil, err
	}
	uids := make([]string, len(rows))
	for i, row := range rows {
		uids[i] = row.UID
	}
	conditions, err := q.ReadConditions(ctx, uids)
	if err != nil {
		return nil, err
	}
	blockers, err := q.ReadIdleBlockers(ctx, uids)
	if err != nil {
		return nil, err
	}
	of := make(map[string]children, len(rows))
	for _, c := range conditions {
		entry := of[c.EnvironmentUID]
		entry.conditions = append(entry.conditions, c)
		of[c.EnvironmentUID] = entry
	}
	for _, b := range blockers {
		entry := of[b.EnvironmentUID]
		entry.blockers = append(entry.blockers, b)
		of[b.EnvironmentUID] = entry
	}
	environments := make([]environmentapi.Environment, len(rows))
	for i, row := range rows {
		environment, err := typedEnvironment(row, of[row.UID])
		if err != nil {
			return nil, err
		}
		if environment.Status.RuntimeAssignment, err = runtimeAssignmentColumns(row).value(); err != nil {
			return nil, err
		}
		environments[i] = *environment
	}
	return environments, nil
}

// ListPage returns the namespace's recorded Environments in name order: after the name after, at most limit of them when
// limit is positive. next names the last one returned when more follow.
func (s *Store) ListPage(ctx context.Context, namespace, after string, limit int64) (items []environmentapi.Environment, next string, err error) {
	if namespace == "" {
		return nil, "", errors.New("recorded Environments are listed per namespace")
	}
	var pageSize int64
	if limit > 0 {
		pageSize = limit + 1
	}
	if err := s.snapshot(ctx, func(q *sqlcdb.Queries) error {
		items, err = readEnvironments(ctx, q, sqlcdb.ReadEnvironmentsParams{Namespace: namespace, AfterName: after, PageSize: pageSize})
		return err
	}); err != nil {
		return nil, "", err
	}
	if limit > 0 && int64(len(items)) > limit {
		items = items[:limit]
		next = items[limit-1].Name
	}
	return items, next, nil
}

func key(namespace, name string) string { return namespace + "/" + name }

// record normalizes the values for equality checks, excluding separately compared fields.
func record(environment *environmentapi.Environment) ([]byte, error) {
	stored := environment.DeepCopy()
	stored.Revision = ""
	stored.Status.RuntimeAssignment = nil
	return json.Marshal(stored)
}

// TryEnvironmentLock serializes control-plane writes to one Environment for the transaction.
func TryEnvironmentLock(ctx context.Context, tx *sql.Tx, namespace, name string) (bool, error) {
	return sqlcdb.New(tx).TryEnvironmentLock(ctx, WriterKey(namespace, name))
}
