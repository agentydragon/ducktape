// Package recordstore is the Environments database. Its rows are the Sandbox records of the controller's namespace.
package recordstore

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"

	"github.com/agentydragon/ducktape/agentplane/environments/internal/sqlcdb"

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
	var row sqlcdb.GetAssignedRow
	var err error
	if s.typedAssignments {
		row, err = sqlcdb.New(s.db).GetAssigned(ctx, sqlcdb.GetAssignedParams{Namespace: name.Namespace, Name: name.Name})
	} else {
		var legacy sqlcdb.GetSandboxRow
		legacy, err = sqlcdb.New(s.db).GetSandbox(ctx, sqlcdb.GetSandboxParams{Namespace: name.Namespace, Name: name.Name})
		row = legacyRow(legacy)
	}
	if errors.Is(err, sql.ErrNoRows) {
		return nil, apierrors.NewNotFound(sandboxResource, name.Name)
	}
	if err != nil {
		return nil, err
	}
	return s.decodeRow(row)
}

func legacyRow(row sqlcdb.GetSandboxRow) sqlcdb.GetAssignedRow {
	return sqlcdb.GetAssignedRow{Object: row.Object, ResourceVersion: row.ResourceVersion, TemplateUID: row.TemplateUID, ActingIdentityName: row.ActingIdentityName, ActingIdentityUID: row.ActingIdentityUID}
}

func (s *Store) decodeRow(row sqlcdb.GetAssignedRow) (*sandboxapi.Sandbox, error) {
	sandbox, err := decode(row.Object, row.ResourceVersion, row.TemplateUID, row.ActingIdentityName, row.ActingIdentityUID)
	if err != nil {
		return nil, err
	}
	if s.typedAssignments {
		sandbox.Status.RuntimeAssignment, err = runtimeAssignmentColumns(row).value()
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
	var pageSize int64
	if limit > 0 {
		pageSize = limit + 1
	}
	params := sqlcdb.ListAssignedParams{Namespace: namespace, AfterName: after, PageSize: pageSize}
	var rows []sqlcdb.ListAssignedRow
	if s.typedAssignments {
		rows, err = sqlcdb.New(s.db).ListAssigned(ctx, params)
	} else {
		var old []sqlcdb.ListSandboxesRow
		old, err = sqlcdb.New(s.db).ListSandboxes(ctx, sqlcdb.ListSandboxesParams(params))
		for _, row := range old {
			rows = append(rows, sqlcdb.ListAssignedRow(legacyRow(sqlcdb.GetSandboxRow(row))))
		}
	}
	if err != nil {
		return nil, "", err
	}
	for _, row := range rows {
		sandbox, err := s.decodeRow(sqlcdb.GetAssignedRow(row))
		if err != nil {
			return nil, "", err
		}
		items = append(items, *sandbox)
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
	name, err := sqlcdb.New(s.db).SandboxName(ctx, sqlcdb.SandboxNameParams{
		Namespace: namespace,
		UID:       string(uid),
	})
	if errors.Is(err, sql.ErrNoRows) {
		return "", apierrors.NewNotFound(sandboxResource, uid)
	}
	return name, err
}

// TrySandboxLock serializes control-plane writes to one Sandbox for the transaction.
func TrySandboxLock(ctx context.Context, tx *sql.Tx, namespace, name string) (bool, error) {
	return sqlcdb.New(tx).TrySandboxLock(ctx, WriterKey(namespace, name))
}
