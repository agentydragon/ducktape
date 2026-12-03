package identitystore

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/agentydragon/ducktape/agentplane/postgres"
	"github.com/google/uuid"
	"github.com/lib/pq"
)

// IdentitiesChannel is notified, in the committing transaction, after every change to the record set.
const IdentitiesChannel = "identity_changes"

var (
	ErrNotFound = errors.New("Identity not found")
	// ErrChanged: the name holds another incarnation than the one the caller named.
	ErrChanged = errors.New("Identity changed")
	// ErrNameTaken: a live Identity of the name exists, and it is not the one this request keyed.
	ErrNameTaken = errors.New("an Identity of that name exists")
	// ErrKeyConflict: the idempotency key was used by a different request.
	ErrKeyConflict = errors.New("idempotency key was used by another request")
	// ErrKeyDeleted: the idempotency key created an Identity that has since been deleted.
	ErrKeyDeleted = errors.New("idempotency key's Identity was deleted")

	// errUnchanged ends a change transaction that found nothing to write; it rolls back the revision bump.
	errUnchanged = errors.New("record set unchanged")
)

// Record is one live Identity.
type Record struct {
	UID         uuid.UUID
	Name        string
	Description string
	// Revision is the record-set revision of this record's last change.
	Revision int64
}

// Keyed is an idempotent request: its key and the digest of the rest of the request.
type Keyed struct{ Key, Digest string }

const recordColumns = `uid, name, description, revision`

type scanner interface{ Scan(...any) error }

func scanRecord(row scanner, extra ...any) (Record, error) {
	var record Record
	err := row.Scan(append([]any{&record.UID, &record.Name, &record.Description, &record.Revision}, extra...)...)
	return record, err
}

// change runs f in one transaction that holds the revision counter, so that the record set's changes commit in
// revision order, and notifies the readers. It takes the counter before any row lock, in every change, so that
// two changes never wait on each other's rows. f returns errUnchanged to roll back a change that wrote nothing.
func (s *Store) change(ctx context.Context, f func(tx *sql.Tx, revision int64) error) error {
	err := postgres.Transaction(ctx, s.db, sql.TxOptions{}, func(tx *sql.Tx) error {
		var revision int64
		if err := tx.QueryRowContext(ctx, `UPDATE identity_revision SET revision = revision + 1 RETURNING revision`).Scan(&revision); err != nil {
			return fmt.Errorf("bump Identity revision: %w", err)
		}
		if err := f(tx, revision); err != nil {
			return err
		}
		return postgres.Notify(ctx, tx, IdentitiesChannel, "")
	})
	if errors.Is(err, errUnchanged) {
		return nil
	}
	return err
}

// Create inserts a live Identity named name. With keyed set, a retry of the same request returns the Identity the
// first call created.
func (s *Store) Create(ctx context.Context, name, description string, keyed *Keyed) (Record, error) {
	var created Record
	err := s.change(ctx, func(tx *sql.Tx, revision int64) error {
		if keyed != nil {
			var digest string
			var deleted bool
			row := tx.QueryRowContext(ctx, `SELECT `+recordColumns+`, request_digest, deleted_at IS NOT NULL FROM identity WHERE idempotency_key = $1`, keyed.Key)
			earlier, err := scanRecord(row, &digest, &deleted)
			switch {
			case err == nil && digest != keyed.Digest:
				return ErrKeyConflict
			case err == nil && deleted:
				return ErrKeyDeleted
			case err == nil:
				created = earlier
				return errUnchanged
			case !errors.Is(err, sql.ErrNoRows):
				return fmt.Errorf("read Identity of idempotency key: %w", err)
			}
		}
		var live bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM identity WHERE name = $1 AND deleted_at IS NULL)`, name).Scan(&live); err != nil {
			return fmt.Errorf("read Identity of name: %w", err)
		}
		if live {
			return ErrNameTaken
		}
		var key, digest *string
		if keyed != nil {
			key, digest = &keyed.Key, &keyed.Digest
		}
		created = Record{UID: uuid.New(), Name: name, Description: description, Revision: revision}
		if _, err := tx.ExecContext(ctx, `INSERT INTO identity (uid, name, description, idempotency_key, request_digest, revision, created_at)
			VALUES ($1, $2, $3, $4, $5, $6, now())`, created.UID, name, description, key, digest, revision); err != nil {
			return fmt.Errorf("insert Identity: %w", err)
		}
		return nil
	})
	return created, err
}

// Get returns the live Identity named name, or ErrNotFound.
func (s *Store) Get(ctx context.Context, name string) (Record, error) {
	record, err := scanRecord(s.db.QueryRowContext(ctx, `SELECT `+recordColumns+` FROM identity WHERE name = $1 AND deleted_at IS NULL`, name))
	if errors.Is(err, sql.ErrNoRows) {
		return Record{}, ErrNotFound
	}
	if err != nil {
		return Record{}, fmt.Errorf("read Identity: %w", err)
	}
	return record, nil
}

// lock reads the live Identity named name for update, or ErrNotFound.
func lock(ctx context.Context, tx *sql.Tx, name string) (Record, error) {
	record, err := scanRecord(tx.QueryRowContext(ctx, `SELECT `+recordColumns+` FROM identity WHERE name = $1 AND deleted_at IS NULL FOR UPDATE`, name))
	if errors.Is(err, sql.ErrNoRows) {
		return Record{}, ErrNotFound
	}
	if err != nil {
		return Record{}, fmt.Errorf("read Identity: %w", err)
	}
	return record, nil
}

// tombstone marks the Identity uid deleted at revision; the row stays so that revisions survive a restart.
func tombstone(ctx context.Context, tx *sql.Tx, uid uuid.UUID, revision int64) error {
	if _, err := tx.ExecContext(ctx, `UPDATE identity SET deleted_at = now(), revision = $2 WHERE uid = $1`, uid, revision); err != nil {
		return fmt.Errorf("delete Identity: %w", err)
	}
	return nil
}

// Delete deletes the incarnation uid of name and returns the revision of the deletion. While claims hold the Identity it returns a *ClaimedError and deletes nothing.
// With validateOnly it makes the same checks, in the same transaction, and deletes nothing.
func (s *Store) Delete(ctx context.Context, name string, uid uuid.UUID, validateOnly bool) (int64, error) {
	var deletedAt int64
	err := s.change(ctx, func(tx *sql.Tx, revision int64) error {
		record, err := lock(ctx, tx, name)
		switch {
		case err != nil:
			return err
		case record.UID != uid:
			return ErrChanged
		}
		if err := refuseWhileClaimed(ctx, tx, uid); err != nil {
			return err
		}
		if err := refuseRegistrationReferences(ctx, tx, name, uid); err != nil {
			return err
		}
		policies := &PolicyTx{ctx: ctx, tx: tx}
		if err := policies.deleteIdentityBindings(uid, validateOnly); err != nil {
			return err
		}
		if validateOnly {
			return errUnchanged
		}
		deletedAt = revision
		return tombstone(ctx, tx, uid, revision)
	})
	return deletedAt, err
}

// Revision is the record-set revision: that of the latest committed change.
func (s *Store) Revision(ctx context.Context) (int64, error) {
	var revision int64
	if err := s.db.QueryRowContext(ctx, `SELECT revision FROM identity_revision`).Scan(&revision); err != nil {
		return 0, fmt.Errorf("read Identity revision: %w", err)
	}
	return revision, nil
}

// Snapshot is the record set as of one revision.
type Snapshot struct {
	Revision int64
	Live     []Record
	// Deleted are the deletion revisions of the requested incarnations that are gone.
	Deleted map[uuid.UUID]int64
}

// Snapshot reads the record set in one consistent read, and the deletion revisions of the incarnations in held.
func (s *Store) Snapshot(ctx context.Context, held []uuid.UUID) (Snapshot, error) {
	var snapshot Snapshot
	err := postgres.ReadTransaction(ctx, s.db, sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true}, func(tx *sql.Tx) error {
		if err := tx.QueryRowContext(ctx, `SELECT revision FROM identity_revision`).Scan(&snapshot.Revision); err != nil {
			return fmt.Errorf("read Identity revision: %w", err)
		}
		live, err := tx.QueryContext(ctx, `SELECT `+recordColumns+` FROM identity WHERE deleted_at IS NULL`)
		if err != nil {
			return fmt.Errorf("read Identities: %w", err)
		}
		defer live.Close()
		for live.Next() {
			record, err := scanRecord(live)
			if err != nil {
				return fmt.Errorf("read Identity: %w", err)
			}
			snapshot.Live = append(snapshot.Live, record)
		}
		if err := live.Err(); err != nil {
			return fmt.Errorf("read Identities: %w", err)
		}
		snapshot.Deleted = map[uuid.UUID]int64{}
		if len(held) == 0 {
			return nil
		}
		held := pq.Array(uuidStrings(held))
		deleted, err := tx.QueryContext(ctx, `SELECT uid, revision FROM identity WHERE deleted_at IS NOT NULL AND uid = ANY($1::uuid[])`, held)
		if err != nil {
			return fmt.Errorf("read deleted Identities: %w", err)
		}
		defer deleted.Close()
		for deleted.Next() {
			var uid uuid.UUID
			var revision int64
			if err := deleted.Scan(&uid, &revision); err != nil {
				return fmt.Errorf("read deleted Identity: %w", err)
			}
			snapshot.Deleted[uid] = revision
		}
		return deleted.Err()
	})
	return snapshot, err
}

func uuidStrings(uids []uuid.UUID) []string {
	out := make([]string, len(uids))
	for i, uid := range uids {
		out[i] = uid.String()
	}
	return out
}
