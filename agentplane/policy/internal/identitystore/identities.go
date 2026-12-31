package identitystore

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/agentydragon/ducktape/agentplane/policy/api/resourcev1"
	"github.com/agentydragon/ducktape/agentplane/policy/internal/sqlcdb"
	"github.com/agentydragon/ducktape/agentplane/postgres"
	"github.com/google/uuid"
	"google.golang.org/protobuf/proto"
)

// IdentitiesChannel is notified, in the committing transaction, after every change to the record set.
const IdentitiesChannel = "identity_changes"

var (
	ErrNotFound = errors.New("Identity not found")
	// ErrChanged: the name holds another incarnation than the one the caller named.
	ErrChanged = errors.New("Identity changed")
	// ErrNameTaken: a live Identity of the name exists, and it is not the one this request keyed.
	ErrNameTaken = errors.New("an Identity of that name exists")
	// ErrLoginTaken: another live Identity already has the login.
	ErrLoginTaken = errors.New("an Identity with that OIDC login exists")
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
	Revision  int64
	OidcLogin *resourcev1.OidcLogin
}

type identityRow sqlcdb.IdentityByUIDRow

func (row identityRow) record() Record {
	record := Record{UID: row.UID, Name: row.Name, Description: row.Description, Revision: row.Revision}
	// identity_oidc_login_pair ensures both columns have the same nullability.
	if row.OidcIssuer != nil {
		record.OidcLogin = &resourcev1.OidcLogin{Issuer: *row.OidcIssuer, Subject: *row.OidcSubject}
	}
	return record
}

// Keyed is an idempotent request: its key and the digest of the rest of the request.
type Keyed struct{ Key, Digest string }

// change runs f in one transaction that holds the revision counter, so that the record set's changes commit in
// revision order, and notifies the readers. It takes the counter before any row lock, in every change, so that
// two changes never wait on each other's rows. f returns errUnchanged to roll back a change that wrote nothing.
func (s *Store) change(ctx context.Context, f func(tx *sql.Tx, revision int64) error) error {
	err := postgres.Transaction(ctx, s.db, sql.TxOptions{}, func(tx *sql.Tx) error {
		revision, err := sqlcdb.New(tx).AdvanceIdentity(ctx)
		if err != nil {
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
func (s *Store) Create(ctx context.Context, name, description string, login *resourcev1.OidcLogin, keyed *Keyed) (Record, error) {
	var created Record
	err := s.change(ctx, func(tx *sql.Tx, revision int64) error {
		if keyed != nil {
			row, err := sqlcdb.New(tx).ReplayIdentity(ctx, &keyed.Key)
			switch {
			case err == nil && (row.RequestDigest == nil || *row.RequestDigest != keyed.Digest):
				return ErrKeyConflict
			case err == nil && row.Deleted:
				return ErrKeyDeleted
			case err == nil:
				created = (identityRow{
					UID: row.UID, Name: row.Name, Description: row.Description, Revision: row.Revision,
					OidcIssuer: row.OidcIssuer, OidcSubject: row.OidcSubject,
				}).record()
				return errUnchanged
			case !errors.Is(err, sql.ErrNoRows):
				return fmt.Errorf("read Identity of idempotency key: %w", err)
			}
		}
		live, err := sqlcdb.New(tx).IdentityExists(ctx, name)
		if err != nil {
			return fmt.Errorf("read Identity of name: %w", err)
		}
		if live {
			return ErrNameTaken
		}
		var key, digest *string
		if keyed != nil {
			key, digest = &keyed.Key, &keyed.Digest
		}
		created = Record{UID: uuid.New(), Name: name, Description: description, Revision: revision, OidcLogin: proto.CloneOf(login)}
		var issuer, subject *string
		if login != nil {
			issuer = new(login.GetIssuer())
			subject = new(login.GetSubject())
		}
		inserted, err := sqlcdb.New(tx).InsertIdentity(ctx, sqlcdb.InsertIdentityParams{
			UID:            created.UID,
			Name:           name,
			Description:    description,
			IdempotencyKey: key,
			RequestDigest:  digest,
			Revision:       revision,
			OidcIssuer:     issuer,
			OidcSubject:    subject,
		})
		if err != nil {
			return fmt.Errorf("insert Identity: %w", err)
		}
		if inserted == 0 {
			return ErrLoginTaken
		}
		return nil
	})
	return created, err
}

// Get returns the live Identity named name, or ErrNotFound.
func (s *Store) Get(ctx context.Context, name string) (Record, error) {
	row, err := sqlcdb.New(s.db).IdentityByName(ctx, name)
	return liveRecord(identityRow(row), err)
}

func (s *Store) GetByUID(ctx context.Context, uid uuid.UUID) (Record, error) {
	row, err := sqlcdb.New(s.db).IdentityByUID(ctx, uid)
	return liveRecord(identityRow(row), err)
}

func liveRecord(row identityRow, err error) (Record, error) {
	if errors.Is(err, sql.ErrNoRows) {
		return Record{}, ErrNotFound
	}
	if err != nil {
		return Record{}, fmt.Errorf("read Identity: %w", err)
	}
	return row.record(), nil
}

// lock reads the live Identity named name for update, or ErrNotFound.
func lock(ctx context.Context, tx *sql.Tx, name string) (Record, error) {
	row, err := sqlcdb.New(tx).LockIdentity(ctx, name)
	return liveRecord(identityRow(row), err)
}

// tombstone marks the Identity uid deleted at revision; the row stays so that revisions survive a restart.
func tombstone(ctx context.Context, tx *sql.Tx, uid uuid.UUID, revision int64) error {
	if err := sqlcdb.New(tx).DeleteIdentity(ctx, uid, revision); err != nil {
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
		if err := refuseRegistrationReferences(ctx, tx, uid); err != nil {
			return err
		}
		policies := newPolicyTx(ctx, tx)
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
	revision, err := sqlcdb.New(s.db).IdentityRevision(ctx)
	if err != nil {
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
	err := postgres.ReadTransaction(ctx, s.db, postgres.SnapshotOptions(), func(tx *sql.Tx) error {
		value, err := sqlcdb.New(tx).IdentityRevision(ctx)
		snapshot.Revision = value
		if err != nil {
			return fmt.Errorf("read Identity revision: %w", err)
		}
		live, err := sqlcdb.New(tx).LiveIdentities(ctx)
		if err != nil {
			return fmt.Errorf("read Identities: %w", err)
		}
		for _, row := range live {
			snapshot.Live = append(snapshot.Live, identityRow(row).record())
		}
		if len(held) == 0 {
			snapshot.Deleted = map[uuid.UUID]int64{}
			return nil
		}
		deleted, err := sqlcdb.New(tx).DeletedVersions(ctx, held)
		if err != nil {
			return fmt.Errorf("read deleted Identities: %w", err)
		}
		snapshot.Deleted = make(map[uuid.UUID]int64, len(deleted))
		for _, row := range deleted {
			snapshot.Deleted[row.UID] = row.Revision
		}
		return nil
	})
	return snapshot, err
}
