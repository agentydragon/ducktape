package recordstore

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/sqlcdb"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/templatespec"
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

func scanTemplate(row sqlcdb.TemplateField, err error) (Template, error) {
	t := Template{Name: row.Name, UID: row.UID}
	if errors.Is(err, sql.ErrNoRows) {
		return t, ErrTemplateNotFound
	}
	if err != nil {
		return t, err
	}
	t.Spec.StateVolume.Name = row.StateName
	t.Spec.StateVolume.Layout.Type = templatespec.VolumeLayoutType(row.StateLayout)
	if row.StateFilesystem != nil {
		t.Spec.StateVolume.Layout.Filesystem = *row.StateFilesystem
	}
	if err := json.Unmarshal(row.StateClaim, &t.Spec.StateVolume.Claim); err != nil {
		return t, err
	}
	if row.RuntimeName != nil {
		r := &templatespec.StateVolume{Name: *row.RuntimeName}
		r.Layout.Type = templatespec.VolumeLayoutType(*row.RuntimeLayout)
		if row.RuntimeFilesystem != nil {
			r.Layout.Filesystem = *row.RuntimeFilesystem
		}
		if err := json.Unmarshal(row.RuntimeClaim, &r.Claim); err != nil {
			return t, err
		}
		t.Spec.RuntimeVolume = r
	}
	if row.WorkspaceName != nil {
		w := &templatespec.WorkspaceVolume{Name: *row.WorkspaceName}
		w.Layout.Type = templatespec.VolumeLayoutType(*row.WorkspaceLayout)
		if row.WorkspaceFilesystem != nil {
			w.Layout.Filesystem = *row.WorkspaceFilesystem
		}
		if err := json.Unmarshal(row.WorkspaceClaim, &w.Claim); err != nil {
			return t, err
		}
		t.Spec.WorkspaceVolume = w
	}
	switch row.Backend {
	case "pod":
		err = json.Unmarshal(row.Pod, &t.Spec.Pod)
	case "vm":
		err = json.Unmarshal(row.Vm, &t.Spec.VM)
	case "firecracker":
		fc := &templatespec.FirecrackerTemplate{BootImage: *row.BootImage, RunnerImage: *row.RunnerImage, VCPUCount: row.VcpuCount.Int32, MemoryMiB: row.MemoryMib.Int64}
		err = json.Unmarshal(row.Pod, &fc.Pod)
		t.Spec.Firecracker = fc
	default:
		return t, fmt.Errorf("unknown backend %q for template %q", row.Backend, t.Name)
	}
	return t, err
}

// Template returns the template of this name.
func (s *Store) Template(ctx context.Context, name string) (Template, error) {
	return scanTemplate(s.queries.Template(ctx, name))
}

// TemplateByUID reads the live template of the referenced incarnation.
func (s *Store) TemplateByUID(ctx context.Context, uid string) (Template, error) {
	id, err := uuid.Parse(uid)
	if err != nil {
		return Template{}, err
	}
	return scanTemplate(s.queries.TemplateByUID(ctx, id))
}

// TemplateNames returns the names of all templates, sorted.
func (s *Store) TemplateNames(ctx context.Context) ([]string, error) {
	return s.queries.TemplateNames(ctx)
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
	return scanTemplate(s.queries.CreatedTemplate(ctx, sqlcdb.CreatedTemplateParams{
		Name:     name,
		Caller:   key.Caller,
		Key:      textKey,
		KeyBytes: bytesKey,
	}))
}

func templateFields(name string, uid uuid.UUID, spec *templatespec.SandboxTemplateSpec) (sqlcdb.WriteTemplateParams, error) {
	state := &spec.StateVolume
	row := sqlcdb.WriteTemplateParams{
		Name: name, UID: uid,
		StateName: state.Name, StateLayout: string(state.Layout.Type),
	}
	if state.Layout.Filesystem != "" {
		row.StateFilesystem = &state.Layout.Filesystem
	}
	var err error
	if row.StateClaim, err = json.Marshal(state.Claim); err != nil {
		return row, err
	}
	if r := spec.RuntimeVolume; r != nil {
		layout := string(r.Layout.Type)
		row.RuntimeName = &r.Name
		row.RuntimeLayout = &layout
		if r.Layout.Filesystem != "" {
			row.RuntimeFilesystem = &r.Layout.Filesystem
		}
		if row.RuntimeClaim, err = json.Marshal(r.Claim); err != nil {
			return row, err
		}
	}
	if w := spec.WorkspaceVolume; w != nil {
		layout := string(w.Layout.Type)
		row.WorkspaceName = &w.Name
		row.WorkspaceLayout = &layout
		if w.Layout.Filesystem != "" {
			row.WorkspaceFilesystem = &w.Layout.Filesystem
		}
		if row.WorkspaceClaim, err = json.Marshal(w.Claim); err != nil {
			return row, err
		}
	}
	switch {
	case spec.Pod != nil && spec.VM == nil && spec.Firecracker == nil:
		row.Backend = "pod"
		row.Pod, err = json.Marshal(spec.Pod)
	case spec.VM != nil && spec.Pod == nil && spec.Firecracker == nil:
		row.Backend = "vm"
		row.Vm, err = json.Marshal(spec.VM)
	case spec.Firecracker != nil && spec.Pod == nil && spec.VM == nil:
		fc := spec.Firecracker
		row.Backend = "firecracker"
		row.Pod, err = json.Marshal(fc.Pod)
		row.BootImage = &fc.BootImage
		row.RunnerImage = &fc.RunnerImage
		row.VcpuCount = sql.NullInt32{Int32: fc.VCPUCount, Valid: true}
		row.MemoryMib = sql.NullInt64{Int64: fc.MemoryMiB, Valid: true}
	default:
		return row, fmt.Errorf("template %q must have exactly one backend", name)
	}
	return row, err
}

// CreateTemplate stores a new template under a fresh UID. With a key, a retry of the same create returns the
// template it made; a different spec under the key, or a key whose template is gone, is ErrTemplateExists.
func (s *Store) CreateTemplate(ctx context.Context, name string, spec *templatespec.SandboxTemplateSpec, key *TemplateCreateKey) (created Template, err error) {
	var digest string
	if key != nil {
		encoded, err := json.Marshal(spec)
		if err != nil {
			return created, err
		}
		sum := sha256.Sum256(encoded)
		digest = hex.EncodeToString(sum[:])
	}
	err = s.transaction(ctx, func(tx *sql.Tx, q *sqlcdb.Queries) error {
		if key != nil {
			past, found, err := createdByKey(ctx, q, name, *key, digest)
			if found || err != nil {
				created = past
				return err
			}
		}
		created = Template{Name: name, UID: uuid.New(), Spec: *spec}
		row, err := templateFields(name, created.UID, spec)
		if err != nil {
			return err
		}
		inserted, err := q.WriteTemplate(ctx, row)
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
			return q.InsertTemplateKey(ctx, sqlcdb.InsertTemplateKeyParams{
				Name:        name,
				Caller:      key.Caller,
				Key:         textKey,
				KeyBytes:    bytesKey,
				Digest:      digest,
				TemplateUID: created.UID,
			})
		}
		// The name is taken. A concurrent retry of this create may have taken it: the insert waited for its commit,
		// and this statement sees the key it recorded.
		if key != nil {
			past, found, err := createdByKey(ctx, q, name, *key, digest)
			if found || err != nil {
				created = past
				return err
			}
		}
		return ErrTemplateExists
	})
	return created, err
}

func createdByKey(ctx context.Context, q *sqlcdb.Queries, name string, key TemplateCreateKey, digest string) (Template, bool, error) {
	var past string
	var uid uuid.UUID
	textKey, bytesKey := key.databaseValues()
	templateKeyRow, err := q.TemplateKey(ctx, sqlcdb.TemplateKeyParams{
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
	current, err := scanTemplate(q.Template(ctx, name))
	if errors.Is(err, ErrTemplateNotFound) || (err == nil && current.UID != uid) {
		return Template{}, false, ErrTemplateExists
	}
	return current, err == nil, err
}

// UpdateTemplate replaces the spec of the template of this name and UID.
func (s *Store) UpdateTemplate(ctx context.Context, name string, uid uuid.UUID, spec *templatespec.SandboxTemplateSpec) (Template, error) {
	row, err := templateFields(name, uid, spec)
	if err != nil {
		return Template{}, err
	}
	err = s.transaction(ctx, func(tx *sql.Tx, q *sqlcdb.Queries) error {
		if err := lockTemplate(ctx, q, name, uid); err != nil {
			return err
		}
		row.ReplaceExisting = true
		if _, err := q.WriteTemplate(ctx, row); err != nil {
			return err
		}
		return postgres.Notify(ctx, tx, TemplateChannel, name)
	})
	return Template{Name: name, UID: uid, Spec: *spec}, err
}

// DeleteTemplate removes the template of this name and UID. Sandboxes naming it fail their next start.
func (s *Store) DeleteTemplate(ctx context.Context, name string, uid uuid.UUID) error {
	return s.transaction(ctx, func(tx *sql.Tx, q *sqlcdb.Queries) error {
		if err := lockTemplate(ctx, q, name, uid); err != nil {
			return err
		}
		if err := q.DeleteTemplate(ctx, name); err != nil {
			return err
		}
		return postgres.Notify(ctx, tx, TemplateChannel, name)
	})
}

// lockTemplate holds the template of this name until the transaction ends, if it is the one of this UID.
func lockTemplate(ctx context.Context, q *sqlcdb.Queries, name string, uid uuid.UUID) error {
	current, err := q.LockTemplate(ctx, name)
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
