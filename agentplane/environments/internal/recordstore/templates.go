package recordstore

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"

	"github.com/agentydragon/ducktape/agentplane/environments/internal/sqlcdb"

	"github.com/agentydragon/ducktape/agentplane/environments/templatespec"
	"github.com/agentydragon/ducktape/agentplane/postgres"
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
	Spec templatespec.SandboxTemplateSpec
}

// TemplateCreateKey is one caller's idempotency key for a create.
type TemplateCreateKey struct{ Caller, Key string }

// databaseValues leaves text keys readable by older Environments replicas during a roll.
func (k TemplateCreateKey) databaseValues() (text *string, binary []byte) {
	if strings.ContainsRune(k.Key, 0) {
		return nil, []byte(k.Key)
	}
	return &k.Key, nil
}

func scanTemplate(row sqlcdb.EnvironmentTemplate, err error) (Template, error) {
	t := Template{Name: row.Name, UID: row.UID}
	spec := row.Spec
	if errors.Is(err, sql.ErrNoRows) {
		return t, ErrTemplateNotFound
	}
	if err != nil {
		return t, err
	}
	return t, json.Unmarshal(spec, &t.Spec)
}

func readTemplate(ctx context.Context, db sqlcdb.DBTX, name string) (Template, error) {
	return scanTemplate(sqlcdb.New(db).Template(ctx, name))
}

// Template returns the template of this name.
func (s *Store) Template(ctx context.Context, name string) (Template, error) {
	return readTemplate(ctx, s.db, name)
}

// TemplateByUID reads the live template of the referenced incarnation.
func (s *Store) TemplateByUID(ctx context.Context, uid string) (Template, error) {
	id, err := uuid.Parse(uid)
	if err != nil {
		return Template{}, err
	}
	return scanTemplate(sqlcdb.New(s.db).TemplateByUID(ctx, id))
}

// TemplateNames returns the names of all templates, sorted.
func (s *Store) TemplateNames(ctx context.Context) ([]string, error) {
	return sqlcdb.New(s.db).TemplateNames(ctx)
}

// SubscribeTemplateNames calls changed, synchronously and without dropping any, with the name of every template
// created, updated or deleted; changed must return promptly. A connection gap loses names: reconnected is signalled
// after a change of the LISTEN connection.
func (s *Store) SubscribeTemplateNames(changed func(name string)) (reconnected <-chan struct{}, stop func(), err error) {
	if s.changes == nil {
		return nil, nil, errors.New("Sandbox record store is not listening")
	}
	return s.changes.SubscribePayload(TemplateChannel, changed)
}

// TemplateCreatedBy returns the template of this name that the keyed create made, while it still exists.
func (s *Store) TemplateCreatedBy(ctx context.Context, name string, key TemplateCreateKey) (Template, error) {
	textKey, bytesKey := key.databaseValues()
	return scanTemplate(sqlcdb.New(s.db).CreatedTemplate(ctx, sqlcdb.CreatedTemplateParams{
		Name:     name,
		Caller:   key.Caller,
		Key:      textKey,
		KeyBytes: bytesKey,
	}))
}

// CreateTemplate stores a new template under a fresh UID. With a key, a retry of the same create returns the
// template it made; a different spec under the key, or a key whose template is gone, is ErrTemplateExists.
func (s *Store) CreateTemplate(ctx context.Context, name string, spec *templatespec.SandboxTemplateSpec, key *TemplateCreateKey) (created Template, err error) {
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
		result, err := sqlcdb.New(tx).InsertTemplate(ctx, sqlcdb.InsertTemplateParams{
			Name: name,
			UID:  created.UID,
			Spec: encoded,
		})
		if err != nil {
			return err
		}
		inserted := result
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
			textKey, bytesKey := key.databaseValues()
			err = sqlcdb.New(tx).InsertTemplateKey(ctx, sqlcdb.InsertTemplateKeyParams{
				Name:        name,
				Caller:      key.Caller,
				Key:         textKey,
				KeyBytes:    bytesKey,
				Digest:      digest,
				TemplateUID: created.UID,
			})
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
	textKey, bytesKey := key.databaseValues()
	templateKeyRow, err := sqlcdb.New(tx).TemplateKey(ctx, sqlcdb.TemplateKeyParams{
		Name:     name,
		Caller:   key.Caller,
		Key:      textKey,
		KeyBytes: bytesKey,
	})
	past, uid = templateKeyRow.Digest, templateKeyRow.TemplateUID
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
func (s *Store) UpdateTemplate(ctx context.Context, name string, uid uuid.UUID, spec *templatespec.SandboxTemplateSpec) (Template, error) {
	encoded, err := json.Marshal(spec)
	if err != nil {
		return Template{}, err
	}
	err = postgres.Transaction(ctx, s.db, sql.TxOptions{}, func(tx *sql.Tx) error {
		if err := lockTemplate(ctx, tx, name, uid); err != nil {
			return err
		}
		if err := sqlcdb.New(tx).UpdateTemplate(ctx, sqlcdb.UpdateTemplateParams{
			Name: name,
			Spec: encoded,
		}); err != nil {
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
		if err := sqlcdb.New(tx).DeleteTemplate(ctx, name); err != nil {
			return err
		}
		return postgres.Notify(ctx, tx, TemplateChannel, name)
	})
}

// lockTemplate holds the template of this name until the transaction ends, if it is the one of this UID.
func lockTemplate(ctx context.Context, tx *sql.Tx, name string, uid uuid.UUID) error {
	current, err := sqlcdb.New(tx).LockTemplate(ctx, name)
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
