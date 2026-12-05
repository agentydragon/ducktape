// Package recordstore is the Environments database. It holds a copy of every Sandbox record in the controller's
// namespace, written from the Sandbox custom resources, which stay the authority.
package recordstore

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/agentydragon/ducktape/agentplane/crds"
	"github.com/agentydragon/ducktape/agentplane/postgres"
	"github.com/agentydragon/ducktape/agentplane/postgres/migrate"
	"github.com/agentydragon/ducktape/agentplane/postgres/wakeups"
	sandboxapi "github.com/agentydragon/ducktape/agentplane/sandboxes/api"
	"github.com/lib/pq"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/resourceversion"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// Channel is notified, in the committing transaction, with the "namespace/name" key of every changed row.
const Channel = "sandbox_record_changes"

// Store is an open connection pool on the migrated database.
type Store struct {
	db          *sql.DB
	databaseURL string
	// sandboxes checks the store's own writes against the Sandbox CRD.
	sandboxes *crds.Validator
	// changes follows Channel once Listen ran.
	changes *wakeups.Hub
}

// Open applies the migrations, then opens a pool of at most maxConnections and verifies it. A failing migration or
// an unreachable database is an error: the process must not run against a partially initialized schema.
func Open(ctx context.Context, databaseURL string, maxConnections int) (*Store, error) {
	sandboxes, err := crds.SandboxValidator(sandboxapi.GroupVersion.Version)
	if err != nil {
		return nil, err
	}
	if err := migrate.Run(ctx, databaseURL, Up); err != nil {
		return nil, fmt.Errorf("migrate Environments database: %w", err)
	}
	db, err := postgres.Open(ctx, databaseURL, maxConnections, maxConnections/2)
	if err != nil {
		return nil, fmt.Errorf("Environments PostgreSQL unavailable: %w", err)
	}
	return &Store{db: db, databaseURL: databaseURL, sandboxes: sandboxes}, nil
}

// Listen starts following Channel, which the Subscribe methods and Ready need. It returns once the LISTEN connection
// is up; the connection reconnects by itself, and every reconnect wakes the subscribers.
func (s *Store) Listen(ctx context.Context) error {
	if s.changes != nil {
		return errors.New("Sandbox record store is already listening")
	}
	hub, err := wakeups.Listen(ctx, s.databaseURL, Channel)
	if err != nil {
		return fmt.Errorf("listen to Sandbox record changes: %w", err)
	}
	s.changes = hub
	return nil
}

// SubscribeName returns a signal that holds a pending wakeup after the named row changed or the LISTEN connection
// was re-established, and the function that ends the subscription. The reader re-reads on the signal.
func (s *Store) SubscribeName(name types.NamespacedName) (<-chan struct{}, func(), error) {
	if s.changes == nil {
		return nil, nil, errors.New("Sandbox record store is not listening")
	}
	return s.changes.SubscribeKey(Channel, key(name.Namespace, name.Name))
}

// Subscribe returns a signal that holds a pending wakeup after any row change or a change of the LISTEN connection,
// and the function that ends the subscription.
func (s *Store) Subscribe() (<-chan struct{}, func(), error) {
	if s.changes == nil {
		return nil, nil, errors.New("Sandbox record store is not listening")
	}
	return s.changes.Subscribe(Channel)
}

// SubscribeNames calls changed, synchronously and without dropping any, with the name of every changed row; changed
// must return promptly. A connection gap loses names: reconnected is the Subscribe signal, and Generation tells a
// connection change apart.
func (s *Store) SubscribeNames(changed func(types.NamespacedName)) (reconnected <-chan struct{}, stop func(), err error) {
	if s.changes == nil {
		return nil, nil, errors.New("Sandbox record store is not listening")
	}
	stopNames, err := s.changes.SubscribePayload(Channel, func(payload string) {
		namespace, name, found := strings.Cut(payload, "/")
		if !found {
			slog.Error("ignore a Sandbox record change without a namespace", "payload", payload)
			return
		}
		changed(types.NamespacedName{Namespace: namespace, Name: name})
	})
	if err != nil {
		return nil, nil, err
	}
	signal, stopSignal, err := s.Subscribe()
	if err != nil {
		stopNames()
		return nil, nil, err
	}
	return signal, func() { stopNames(); stopSignal() }, nil
}

// Generation changes each time the LISTEN connection drops or is re-established.
func (s *Store) Generation() uint64 { return s.changes.Generation() }

// Ready reports whether no change notice is being lost: a round trip on the LISTEN connection succeeds.
func (s *Store) Ready() error {
	if s.changes == nil {
		return errors.New("Sandbox record store is not listening")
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

// Get returns the recorded Sandbox with this name, with its resource version, or a Kubernetes NotFound error.
func (s *Store) Get(ctx context.Context, name types.NamespacedName) (*sandboxapi.Sandbox, error) {
	var object []byte
	var version string
	err := s.db.QueryRowContext(ctx, `SELECT object, resource_version::text FROM sandbox_record
		WHERE namespace = $1 AND name = $2`, name.Namespace, name.Name).Scan(&object, &version)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, apierrors.NewNotFound(sandboxResource, name.Name)
	}
	if err != nil {
		return nil, err
	}
	return decode(object, version)
}

// List returns the namespace's recorded Sandboxes in name order: after the name after, at most limit of them when
// limit is positive. next names the last one returned when more follow.
func (s *Store) List(ctx context.Context, namespace, after string, limit int64) (items []sandboxapi.Sandbox, next string, err error) {
	if namespace == "" {
		return nil, "", errors.New("recorded Sandboxes are listed per namespace")
	}
	query := `SELECT object, resource_version::text FROM sandbox_record WHERE namespace = $1 AND name > $2 ORDER BY name`
	args := []any{namespace, after}
	if limit > 0 {
		// One more than asked tells whether more follow.
		query += ` LIMIT $3`
		args = append(args, limit+1)
	}
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, "", err
	}
	defer rows.Close()
	for rows.Next() {
		var object []byte
		var version string
		if err := rows.Scan(&object, &version); err != nil {
			return nil, "", err
		}
		sandbox, err := decode(object, version)
		if err != nil {
			return nil, "", err
		}
		items = append(items, *sandbox)
	}
	if err := rows.Err(); err != nil {
		return nil, "", err
	}
	if limit > 0 && int64(len(items)) > limit {
		items = items[:limit]
		next = items[limit-1].Name
	}
	return items, next, nil
}

// Put records the Sandbox as observed. It replaces the row of its name, an earlier Sandbox's included, only when its
// resource version is newer, so a stale copy never overwrites a newer one.
func (s *Store) Put(ctx context.Context, sandbox *sandboxapi.Sandbox) error {
	version, object, err := encode(sandbox)
	if err != nil {
		return err
	}
	return s.change(ctx, sandbox.Namespace, sandbox.Name, `INSERT INTO sandbox_record (uid, namespace, name, object, resource_version)
		VALUES ($1, $2, $3, $4, $5)
		ON CONFLICT (namespace, name) DO UPDATE SET uid = EXCLUDED.uid, object = EXCLUDED.object,
			resource_version = EXCLUDED.resource_version, mirrored_at = now()
		WHERE sandbox_record.resource_version < EXCLUDED.resource_version`,
		sandbox.UID, sandbox.Namespace, sandbox.Name, object, version)
}

// Replace records a newer version of a Sandbox that has a row. Without one it writes nothing: the Sandbox's removal
// was recorded first.
func (s *Store) Replace(ctx context.Context, sandbox *sandboxapi.Sandbox) error {
	version, object, err := encode(sandbox)
	if err != nil {
		return err
	}
	return s.change(ctx, sandbox.Namespace, sandbox.Name, `UPDATE sandbox_record SET object = $2, resource_version = $3, mirrored_at = now()
		WHERE uid = $1 AND resource_version < $3`, sandbox.UID, object, version)
}

// change runs one write to the named row and, when it changed a row, notifies Channel in the same transaction.
func (s *Store) change(ctx context.Context, namespace, name, query string, args ...any) error {
	return postgres.Transaction(ctx, s.db, sql.TxOptions{}, func(tx *sql.Tx) error {
		result, err := tx.ExecContext(ctx, query, args...)
		if err != nil {
			return err
		}
		changed, err := result.RowsAffected()
		if err != nil || changed == 0 {
			return err
		}
		return postgres.Notify(ctx, tx, Channel, key(namespace, name))
	})
}

func key(namespace, name string) string { return namespace + "/" + name }

// Created and Changed record a Sandbox their caller just wrote to the API server, so a read of its row sees the
// caller's own write; only a create inserts a row. Neither fails the caller, whose write already happened: an error
// leaves the row behind until the leader's mirror copies the change, and is logged. A nil Store records nothing.
func (s *Store) Created(ctx context.Context, sandbox *sandboxapi.Sandbox) {
	if s != nil {
		logFailure(ctx, "record a created Sandbox", sandbox.Name, s.Put(ctx, sandbox))
	}
}

func (s *Store) Changed(ctx context.Context, sandbox *sandboxapi.Sandbox) {
	if s != nil {
		logFailure(ctx, "record a changed Sandbox", sandbox.Name, s.Replace(ctx, sandbox))
	}
}

// Refresh is Changed for a write the API server answers without the object, such as a delete: it records the named
// Sandbox as objects, an uncached reader, returns it now, or drops its row once it is gone.
func (s *Store) Refresh(ctx context.Context, objects client.Reader, name types.NamespacedName) {
	if s != nil {
		logFailure(ctx, "record a Sandbox's current state", name.Name, s.current(ctx, objects, name, s.Replace))
	}
}

func logFailure(ctx context.Context, action, name string, err error) {
	if err != nil {
		slog.WarnContext(ctx, action+"; the leader's mirror copies it later", "sandbox", name, "error", err)
	}
}

// current records the named Sandbox with write as objects returns it now, or drops its row when it is gone. objects
// must read the API server: a row a create wrote after the read began then belongs to a Sandbox the read would have
// returned, so it stays.
func (s *Store) current(
	ctx context.Context, objects client.Reader, name types.NamespacedName,
	write func(context.Context, *sandboxapi.Sandbox) error,
) error {
	began, err := s.now(ctx)
	if err != nil {
		return err
	}
	var sandbox sandboxapi.Sandbox
	err = objects.Get(ctx, name, &sandbox)
	if apierrors.IsNotFound(err) {
		return s.change(ctx, name.Namespace, name.Name,
			`DELETE FROM sandbox_record WHERE namespace = $1 AND name = $2 AND mirrored_at < $3`, name.Namespace, name.Name, began)
	}
	if err != nil {
		return err
	}
	return write(ctx, &sandbox)
}

// Sweep drops the namespace's rows whose Sandbox list does not return, except rows written after the sweep began:
// those belong to Sandboxes created after the listing.
func (s *Store) Sweep(ctx context.Context, namespace string, list func(context.Context) ([]types.UID, error)) error {
	began, err := s.now(ctx)
	if err != nil {
		return err
	}
	present, err := list(ctx)
	if err != nil {
		return err
	}
	uids := make([]string, len(present))
	for i, uid := range present {
		uids[i] = string(uid)
	}
	return postgres.Transaction(ctx, s.db, sql.TxOptions{}, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `DELETE FROM sandbox_record
			WHERE namespace = $1 AND uid <> ALL($2::uuid[]) AND mirrored_at < $3 RETURNING name`, namespace, pq.Array(uids), began)
		if err != nil {
			return err
		}
		var dropped []string
		for rows.Next() {
			var name string
			if err := rows.Scan(&name); err != nil {
				rows.Close()
				return err
			}
			dropped = append(dropped, name)
		}
		if err := errors.Join(rows.Err(), rows.Close()); err != nil {
			return err
		}
		for _, name := range dropped {
			if err := postgres.Notify(ctx, tx, Channel, key(namespace, name)); err != nil {
				return err
			}
		}
		return nil
	})
}

// now is the database's clock, which also stamps mirrored_at.
func (s *Store) now(ctx context.Context) (time.Time, error) {
	var now time.Time
	return now, s.db.QueryRowContext(ctx, `SELECT now()`).Scan(&now)
}

// encode returns the Sandbox's resource version, refused unless it is the decimal integer KEP-5504 guarantees, and
// its record.
func encode(sandbox *sandboxapi.Sandbox) (string, []byte, error) {
	version := sandbox.ResourceVersion
	if _, err := resourceversion.CompareResourceVersion(version, version); err != nil {
		return "", nil, fmt.Errorf("Sandbox %s/%s: %w", sandbox.Namespace, sandbox.Name, err)
	}
	object, err := record(sandbox)
	return version, object, err
}

// record is the stored form of sandbox: its object with its kind, without its resource version, which has a column,
// or its field ownership, which nothing reads.
func record(sandbox *sandboxapi.Sandbox) ([]byte, error) {
	stored := sandbox.DeepCopy()
	stored.ResourceVersion = ""
	stored.ManagedFields = nil
	stored.SetGroupVersionKind(sandboxapi.GroupVersion.WithKind(sandboxapi.SandboxKind))
	return json.Marshal(stored)
}

func decode(object []byte, version string) (*sandboxapi.Sandbox, error) {
	var sandbox sandboxapi.Sandbox
	if err := json.Unmarshal(object, &sandbox); err != nil {
		return nil, fmt.Errorf("decode a recorded Sandbox: %w", err)
	}
	sandbox.ResourceVersion = version
	return &sandbox, nil
}
