package recordstore

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"

	"github.com/agentydragon/ducktape/agentplane/postgres"
	sandboxapi "github.com/agentydragon/ducktape/agentplane/sandboxes/api"
	"github.com/google/uuid"
)

// TemplateChannel is notified, in the committing transaction, with the name of every template created, updated or
// deleted.
const TemplateChannel = "environment_template_changes"

var (
	ErrTemplateNotFound = errors.New("environment template not found")
	// ErrTemplateReplaced is a write naming a UID that its template name no longer holds.
	ErrTemplateReplaced = errors.New("environment template was replaced")
	// ErrTemplateExists is a create whose name is taken, or whose key created another template or one now gone.
	ErrTemplateExists = errors.New("environment template already exists")
)

// Template is what the Sandboxes naming it start from. The store assigns its UID when it is created.
type Template struct {
	Name string
	UID  uuid.UUID
	Spec sandboxapi.SandboxTemplateSpec
}

// TemplateCreateKey is one caller's idempotency key for a create.
type TemplateCreateKey struct{ Caller, Key string }

type templateQueryer interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

func scanTemplate(row *sql.Row) (Template, error) {
	var t Template
	var spec []byte
	err := row.Scan(&t.Name, &t.UID, &spec)
	if errors.Is(err, sql.ErrNoRows) {
		return t, ErrTemplateNotFound
	}
	if err != nil {
		return t, err
	}
	return t, json.Unmarshal(spec, &t.Spec)
}

func readTemplate(ctx context.Context, db templateQueryer, name string) (Template, error) {
	return scanTemplate(db.QueryRowContext(ctx, `SELECT name, uid, spec FROM environment_template WHERE name = $1`, name))
}

// Template returns the template of this name.
func (s *Store) Template(ctx context.Context, name string) (Template, error) {
	return readTemplate(ctx, s.db, name)
}

// TemplateNames returns the names of all templates, sorted.
func (s *Store) TemplateNames(ctx context.Context) ([]string, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT name FROM environment_template ORDER BY name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	names := []string{}
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, err
		}
		names = append(names, name)
	}
	return names, rows.Err()
}

// SubscribeTemplateNames calls changed, synchronously and without dropping any, with the name of every template
// created, updated or deleted; changed must return promptly. A connection gap loses names: reconnected is signalled
// after each notice and each change of the LISTEN connection, and Generation tells a connection change apart.
func (s *Store) SubscribeTemplateNames(changed func(name string)) (reconnected <-chan struct{}, stop func(), err error) {
	if s.changes == nil {
		return nil, nil, errors.New("Sandbox record store is not listening")
	}
	stopNames, err := s.changes.SubscribePayload(TemplateChannel, changed)
	if err != nil {
		return nil, nil, err
	}
	signal, stopSignal, err := s.changes.Subscribe(TemplateChannel)
	if err != nil {
		stopNames()
		return nil, nil, err
	}
	return signal, func() { stopNames(); stopSignal() }, nil
}

// TemplateCreatedBy returns the template of this name that the keyed create made, while it still exists.
func (s *Store) TemplateCreatedBy(ctx context.Context, name string, key TemplateCreateKey) (Template, error) {
	return scanTemplate(s.db.QueryRowContext(ctx, `SELECT t.name, t.uid, t.spec FROM environment_template t
		JOIN environment_template_create_key k ON k.template_uid = t.uid
		WHERE k.name = $1 AND k.caller = $2 AND k.key = $3`, name, key.Caller, key.Key))
}

// CreateTemplate stores a new template under a fresh UID. With a key, a retry of the same create returns the
// template it made; a different spec under the key, or a key whose template is gone, is ErrTemplateExists.
func (s *Store) CreateTemplate(ctx context.Context, name string, spec *sandboxapi.SandboxTemplateSpec, key *TemplateCreateKey) (created Template, err error) {
	encoded, err := json.Marshal(spec)
	if err != nil {
		return created, err
	}
	sum := sha256.Sum256(encoded)
	digest := hex.EncodeToString(sum[:])
	err = postgres.Transaction(ctx, s.db, sql.TxOptions{}, func(tx *sql.Tx) error {
		if key != nil {
			past, found, err := createdByKey(ctx, tx, name, *key, digest)
			if found || err != nil {
				created = past
				return err
			}
		}
		created = Template{Name: name, UID: uuid.New(), Spec: *spec}
		result, err := tx.ExecContext(ctx, `INSERT INTO environment_template (name, uid, spec) VALUES ($1, $2, $3)
			ON CONFLICT (name) DO NOTHING`, name, created.UID, encoded)
		if err != nil {
			return err
		}
		inserted, err := result.RowsAffected()
		if err != nil {
			return err
		}
		if inserted == 1 {
			if err := postgres.Notify(ctx, tx, TemplateChannel, name); err != nil {
				return err
			}
			if key == nil {
				return nil
			}
			_, err = tx.ExecContext(ctx, `INSERT INTO environment_template_create_key (name, caller, key, digest, template_uid)
				VALUES ($1, $2, $3, $4, $5)`, name, key.Caller, key.Key, digest, created.UID)
			return err
		}
		// The name is taken. A concurrent retry of this create may have taken it: the insert waited for its commit,
		// and this statement sees the key it recorded.
		if key != nil {
			past, found, err := createdByKey(ctx, tx, name, *key, digest)
			if found || err != nil {
				created = past
				return err
			}
		}
		return ErrTemplateExists
	})
	return created, err
}

func createdByKey(ctx context.Context, tx *sql.Tx, name string, key TemplateCreateKey, digest string) (Template, bool, error) {
	var past string
	var uid uuid.UUID
	err := tx.QueryRowContext(ctx, `SELECT digest, template_uid FROM environment_template_create_key
		WHERE name = $1 AND caller = $2 AND key = $3`, name, key.Caller, key.Key).Scan(&past, &uid)
	if errors.Is(err, sql.ErrNoRows) {
		return Template{}, false, nil
	}
	if err != nil {
		return Template{}, false, err
	}
	if past != digest {
		return Template{}, false, ErrTemplateExists
	}
	current, err := readTemplate(ctx, tx, name)
	if errors.Is(err, ErrTemplateNotFound) || (err == nil && current.UID != uid) {
		return Template{}, false, ErrTemplateExists
	}
	return current, err == nil, err
}

// UpdateTemplate replaces the spec of the template of this name and UID.
func (s *Store) UpdateTemplate(ctx context.Context, name string, uid uuid.UUID, spec *sandboxapi.SandboxTemplateSpec) (Template, error) {
	encoded, err := json.Marshal(spec)
	if err != nil {
		return Template{}, err
	}
	err = postgres.Transaction(ctx, s.db, sql.TxOptions{}, func(tx *sql.Tx) error {
		if err := lockTemplate(ctx, tx, name, uid); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE environment_template SET spec = $2 WHERE name = $1`, name, encoded); err != nil {
			return err
		}
		return postgres.Notify(ctx, tx, TemplateChannel, name)
	})
	return Template{Name: name, UID: uid, Spec: *spec}, err
}

// DeleteTemplate removes the template of this name and UID. Sandboxes naming it fail their next start.
func (s *Store) DeleteTemplate(ctx context.Context, name string, uid uuid.UUID) error {
	return postgres.Transaction(ctx, s.db, sql.TxOptions{}, func(tx *sql.Tx) error {
		if err := lockTemplate(ctx, tx, name, uid); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM environment_template WHERE name = $1`, name); err != nil {
			return err
		}
		return postgres.Notify(ctx, tx, TemplateChannel, name)
	})
}

// lockTemplate holds the template of this name until the transaction ends, if it is the one of this UID.
func lockTemplate(ctx context.Context, tx *sql.Tx, name string, uid uuid.UUID) error {
	var current uuid.UUID
	err := tx.QueryRowContext(ctx, `SELECT uid FROM environment_template WHERE name = $1 FOR UPDATE`, name).Scan(&current)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return ErrTemplateNotFound
	case err != nil:
		return err
	case current != uid:
		return ErrTemplateReplaced
	}
	return nil
}
