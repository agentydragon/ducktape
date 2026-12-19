// Package recordstore is the Environments database. Its rows are the Sandbox records of the controller's namespace.
package recordstore

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"strings"

	"github.com/agentydragon/ducktape/agentplane/environments/reference"
	"github.com/agentydragon/ducktape/agentplane/postgres"
	"github.com/agentydragon/ducktape/agentplane/postgres/migrate"
	"github.com/agentydragon/ducktape/agentplane/postgres/wakeups"
	sandboxapi "github.com/agentydragon/ducktape/agentplane/sandboxes/api"
	"github.com/google/uuid"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/types"
)

// Channel is notified, in the committing transaction, with the "namespace/name" key of every changed row.
const Channel = "sandbox_record_changes"

var sandboxResource = sandboxapi.GroupVersion.WithResource("sandboxes").GroupResource()

// Store is an open connection pool on the migrated database.
type Store struct {
	db          *sql.DB
	databaseURL string
	// typedAssignments is enabled only after Open applied migration 15. Tests that open historical schemas leave it off.
	typedAssignments bool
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
	return &Store{db: db, databaseURL: databaseURL, typedAssignments: true}, nil
}

// Listen starts following Channel and TemplateChannel, which the Subscribe methods and Ready need. It returns once the
// LISTEN connection is up; the connection reconnects by itself, and every reconnect wakes the subscribers.
func (s *Store) Listen(ctx context.Context) error {
	if s.changes != nil {
		return errors.New("Sandbox record store is already listening")
	}
	hub, err := wakeups.Listen(ctx, s.databaseURL, Channel, TemplateChannel)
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
// must return promptly. A connection gap loses names: reconnected signals connection changes.
func (s *Store) SubscribeNames(changed func(types.NamespacedName)) (reconnected <-chan struct{}, stop func(), err error) {
	if s.changes == nil {
		return nil, nil, errors.New("Sandbox record store is not listening")
	}
	return s.changes.SubscribePayload(Channel, func(payload string) {
		namespace, name, found := strings.Cut(payload, "/")
		if !found {
			slog.Error("ignore a Sandbox record change without a namespace", "payload", payload)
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
	var version, identityName, identityUID string
	var templateUID sql.NullString
	var assignment runtimeAssignmentColumns
	var err error
	if s.typedAssignments {
		err = scanRuntimeAssignmentColumns(s.db.QueryRowContext(ctx, `SELECT s.object, s.resource_version::text, s.template_uid::text,
			COALESCE(s.acting_identity_name, ''), COALESCE(s.acting_identity_uid::text, ''),
			ra.generation, ra.incarnation_uid, ra.host, ra.port, ra.expected_peer_uri, ra.admission, ra.accepted_boot_id
			FROM sandbox_record s LEFT JOIN runtime_assignment ra ON ra.environment_uid = s.uid
			WHERE s.namespace = $1 AND s.name = $2`, name.Namespace, name.Name),
			&object, &version, &templateUID, &identityName, &identityUID, &assignment)
	} else {
		err = s.db.QueryRowContext(ctx, `SELECT object, resource_version::text, template_uid::text,
			COALESCE(acting_identity_name, ''), COALESCE(acting_identity_uid::text, '') FROM sandbox_record
			WHERE namespace = $1 AND name = $2`, name.Namespace, name.Name).Scan(&object, &version, &templateUID, &identityName, &identityUID)
	}
	if errors.Is(err, sql.ErrNoRows) {
		return nil, apierrors.NewNotFound(sandboxResource, name.Name)
	}
	if err != nil {
		return nil, err
	}
	sandbox, err := decode(object, version, templateUID.String, identityName, identityUID)
	if err != nil {
		return nil, err
	}
	if s.typedAssignments {
		sandbox.Status.RuntimeAssignment, err = assignment.value()
		if err != nil {
			return nil, err
		}
	}
	return sandbox, nil
}

// List returns the namespace's recorded Sandboxes in name order: after the name after, at most limit of them when
// limit is positive. next names the last one returned when more follow.
func (s *Store) List(ctx context.Context, namespace, after string, limit int64) (items []sandboxapi.Sandbox, next string, err error) {
	if namespace == "" {
		return nil, "", errors.New("recorded Sandboxes are listed per namespace")
	}
	query := `SELECT s.object, s.resource_version::text, s.template_uid::text, COALESCE(s.acting_identity_name, ''),
		COALESCE(s.acting_identity_uid::text, '') FROM sandbox_record s WHERE s.namespace = $1 AND s.name > $2 ORDER BY s.name`
	if s.typedAssignments {
		query = `SELECT s.object, s.resource_version::text, s.template_uid::text, COALESCE(s.acting_identity_name, ''),
			COALESCE(s.acting_identity_uid::text, ''), ra.generation, ra.incarnation_uid, ra.host, ra.port,
			ra.expected_peer_uri, ra.admission, ra.accepted_boot_id FROM sandbox_record s
			LEFT JOIN runtime_assignment ra ON ra.environment_uid = s.uid
			WHERE s.namespace = $1 AND s.name > $2 ORDER BY s.name`
	}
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
		var version, identityName, identityUID string
		var templateUID sql.NullString
		var assignment runtimeAssignmentColumns
		if s.typedAssignments {
			if err := scanRuntimeAssignmentColumns(rows, &object, &version, &templateUID, &identityName, &identityUID, &assignment); err != nil {
				return nil, "", err
			}
		} else if err := rows.Scan(&object, &version, &templateUID, &identityName, &identityUID); err != nil {
			return nil, "", err
		}
		sandbox, err := decode(object, version, templateUID.String, identityName, identityUID)
		if err != nil {
			return nil, "", err
		}
		if s.typedAssignments {
			sandbox.Status.RuntimeAssignment, err = assignment.value()
			if err != nil {
				return nil, "", err
			}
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

func key(namespace, name string) string { return namespace + "/" + name }

// record is the stored form of sandbox: its object with its kind, without its resource version, which has a column,
// or its field ownership, which nothing reads.
func record(sandbox *sandboxapi.Sandbox) ([]byte, error) {
	stored := sandbox.DeepCopy()
	stored.ResourceVersion = ""
	stored.ManagedFields = nil
	stored.Status.RuntimeAssignment = nil
	stored.SetGroupVersionKind(sandboxapi.GroupVersion.WithKind(reference.SandboxKind))
	return json.Marshal(stored)
}

func decode(object []byte, version, templateUID, identityName, identityUID string) (*sandboxapi.Sandbox, error) {
	var sandbox sandboxapi.Sandbox
	if err := json.Unmarshal(object, &sandbox); err != nil {
		return nil, fmt.Errorf("decode a recorded Sandbox: %w", err)
	}
	sandbox.ResourceVersion = version
	sandbox.Spec.TemplateUID = templateUID
	if sandbox.Spec.Identity != nil && sandbox.Spec.Identity.Name == identityName {
		sandbox.Spec.Identity.UID = identityUID
	}
	return &sandbox, nil
}

// NameByUID resolves a live record; a UID that is not a UUID names none. Callers must still check the UID at use.
func (s *Store) NameByUID(ctx context.Context, namespace, uid string) (string, error) {
	if _, err := uuid.Parse(uid); err != nil {
		return "", apierrors.NewNotFound(sandboxResource, uid)
	}
	var name string
	err := s.db.QueryRowContext(ctx, `SELECT name FROM sandbox_record WHERE namespace = $1 AND uid = $2`, namespace, uid).Scan(&name)
	if errors.Is(err, sql.ErrNoRows) {
		return "", apierrors.NewNotFound(sandboxResource, uid)
	}
	return name, err
}

// SnapshotReader exposes only Environment reads, without migrations or listeners.
type SnapshotReader interface {
	List(context.Context, string, string, int64) ([]sandboxapi.Sandbox, string, error)
	TemplateByUID(context.Context, string) (Template, error)
	Close() error
}

// OpenSnapshotReader uses one connection for sequential scans. The database
// role should also have only SELECT on the tables used by the observer.
func OpenSnapshotReader(ctx context.Context, databaseURL string) (SnapshotReader, error) {
	u, err := url.Parse(postgres.DriverURL(databaseURL))
	if err != nil || (u.Scheme != "postgres" && u.Scheme != "postgresql") {
		return nil, errors.New("shadow requires a PostgreSQL URL")
	}
	q := u.Query()
	q.Set("default_transaction_read_only", "on")
	u.RawQuery = q.Encode()
	db, err := postgres.Open(ctx, u.String(), 1, 1)
	if err != nil {
		return nil, fmt.Errorf("open shadow database: %w", err)
	}
	return &Store{db: db, typedAssignments: true}, nil
}
