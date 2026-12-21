// Package history is the egress proxy's shared decision history: rows every replica appends and every
// replica's admin port reads, a bounded writer for denials, durable admissions, and the change stream
// that tells a reader when to read again. Schema changes run only through the migrations package.
package history

import (
	"context"
	"database/sql"
	"fmt"
	"slices"
	"time"

	"github.com/agentydragon/ducktape/agentplane/egress/internal/database"
	"github.com/agentydragon/ducktape/agentplane/egress/internal/decision"
	"github.com/agentydragon/ducktape/agentplane/postgres"
	"github.com/google/uuid"
	"github.com/lib/pq"
)

// decisionsChannel is notified with every committed batch, to every replica listening.
const decisionsChannel = "agentplane_egress_decisions"

const (
	// MaxCapacity is the most decisions a read returns.
	MaxCapacity = 1000
	// appendChunk bounds the memory used for parallel arrays.
	appendChunk  = 1000
	cleanupBatch = 1000
)

const columns = "event_id, decided_at, producer_id, subject_namespace, subject_name, source_pod_uid, connection_id, " +
	"phase, method, host, port, outcome, reason, binding, policy, rule, substituted, address, " +
	"impersonated_namespace, impersonated_name, subject_identity, subject_identity_uid"

// Store is the decision table. Appends are idempotent on the event ID, so a write whose
// acknowledgement was lost can simply be sent again.
type Store struct {
	db        *sql.DB
	retention time.Duration
	capacity  int
}

// Window is the per-subject visible history bound used by Recent and decision watches.
type Window struct {
	Retention time.Duration
	Capacity  int
}

// NewStore reads and keeps decisions for `retention`, returning at most `capacity` per read.
func NewStore(db *sql.DB, retention time.Duration, capacity int) (*Store, error) {
	if retention <= 0 || capacity < 1 || capacity > MaxCapacity {
		return nil, fmt.Errorf("positive retention and capacity between 1 and %d required: %v, %d", MaxCapacity, retention, capacity)
	}
	return &Store{db: db, retention: retention, capacity: capacity}, nil
}

// Window reports the retention and capacity the store applies to every subject read.
func (s *Store) Window() Window { return Window{Retention: s.retention, Capacity: s.capacity} }

// Append stores the records and notifies listening replicas, in one transaction.
func (s *Store) Append(ctx context.Context, records []decision.Record) error {
	if len(records) == 0 {
		return nil
	}
	return s.write(ctx, func(ctx context.Context, tx *sql.Tx) error {
		for chunk := range slices.Chunk(records, appendChunk) {
			query, args := insertStatement(chunk)
			if _, err := tx.ExecContext(ctx, query, args...); err != nil {
				return err
			}
		}
		for _, payload := range notificationPayloads(records) {
			if err := postgres.Notify(ctx, tx, decisionsChannel, payload); err != nil {
				return err
			}
		}
		return nil
	})
}

// ProbeWrite commits a write to the actual decision table. The probe row is removed within the
// same transaction, so readers never see it and it produces no decision notification.
func (s *Store) ProbeWrite(ctx context.Context) error {
	record := decision.Record{
		EventID: uuid.New(), At: time.Now(), Phase: decision.HTTPRequest,
		Method: "GET", Host: "history-probe.invalid", Port: 80, Outcome: decision.Allow,
	}
	return s.write(ctx, func(ctx context.Context, tx *sql.Tx) error {
		query, args := insertStatement([]decision.Record{record})
		if _, err := tx.ExecContext(ctx, query, args...); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, "DELETE FROM egress_decision WHERE event_id = $1", record.EventID)
		return err
	})
}

func (s *Store) write(ctx context.Context, write func(context.Context, *sql.Tx) error) error {
	ctx, cancel := context.WithTimeout(ctx, database.OperationTimeout)
	defer cancel()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	// Require PostgreSQL to flush WAL before acknowledging the commit, even with a session
	// default of synchronous_commit=off. Replication durability follows the server configuration.
	if _, err := tx.ExecContext(ctx, "SET LOCAL synchronous_commit = on"); err != nil {
		return err
	}
	if err := write(ctx, tx); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	return ctx.Err()
}

func insertStatement(records []decision.Record) (string, []any) {
	const prefix = "INSERT INTO egress_decision (" + columns + ") "
	if len(records) == 1 {
		record := records[0]
		namespace, name, identity, uid := subjectColumns(record.Subject)
		var impersonatedNamespace, impersonatedName *string
		if account := record.Impersonated; account != nil {
			impersonatedNamespace, impersonatedName = &account.Namespace, &account.Name
		}
		return prefix + `VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17, $18, $19, $20, $21, $22)
ON CONFLICT (event_id) DO NOTHING`, []any{
			record.EventID, record.At, record.ProducerID, namespace, name, record.SourcePodUID,
			record.ConnectionID, record.Phase, record.Method, record.Host, record.Port, record.Outcome,
			record.Reason, record.Binding, record.Policy, record.Rule, record.Substituted, record.Address,
			impersonatedNamespace, impersonatedName, identity, uid,
		}
	}

	// Every array has one entry per record, including NULLs.
	colEventID := make([]uuid.UUID, len(records))
	colDecidedAt := make([]time.Time, len(records))
	colProducerID := make([]uuid.UUID, len(records))
	colSubjectNamespace := make([]*string, len(records))
	colSubjectName := make([]*string, len(records))
	colSourcePodUID := make([]*string, len(records))
	colConnectionID := make([]string, len(records))
	colPhase := make([]string, len(records))
	colMethod := make([]string, len(records))
	colHost := make([]string, len(records))
	colPort := make([]int32, len(records))
	colOutcome := make([]string, len(records))
	colReason := make([]*string, len(records))
	colBinding := make([]*string, len(records))
	colPolicy := make([]*string, len(records))
	colRule := make([]*int, len(records))
	colSubstituted := make([]bool, len(records))
	colAddress := make([]*string, len(records))
	colImpersonatedNamespace := make([]*string, len(records))
	colImpersonatedName := make([]*string, len(records))
	colSubjectIdentity := make([]*string, len(records))
	colSubjectIdentityUID := make([]*string, len(records))
	for i, r := range records {
		colSubjectNamespace[i], colSubjectName[i], colSubjectIdentity[i], colSubjectIdentityUID[i] = subjectColumns(r.Subject)
		colEventID[i], colDecidedAt[i], colProducerID[i] = r.EventID, r.At, r.ProducerID
		colSourcePodUID[i], colConnectionID[i] = r.SourcePodUID, r.ConnectionID
		colPhase[i], colMethod[i], colHost[i], colPort[i] = string(r.Phase), r.Method, r.Host, int32(r.Port)
		colOutcome[i], colReason[i] = string(r.Outcome), (*string)(r.Reason)
		colBinding[i], colPolicy[i], colRule[i] = r.Binding, r.Policy, r.Rule
		colSubstituted[i], colAddress[i] = r.Substituted, r.Address

		if a := r.Impersonated; a != nil {
			colImpersonatedNamespace[i], colImpersonatedName[i] = &a.Namespace, &a.Name
		}
	}
	return prefix + `SELECT
    unnest($1::uuid[]),
    unnest($2::timestamptz[]),
    unnest($3::uuid[]),
    unnest($4::varchar[]),
    unnest($5::varchar[]),
    unnest($6::varchar[]),
    unnest($7::text[]),
    unnest($8::text[]),
    unnest($9::text[]),
    unnest($10::text[]),
    unnest($11::int4[]),
    unnest($12::text[]),
    unnest($13::varchar[]),
    unnest($14::varchar[]),
    unnest($15::varchar[]),
    unnest($16::bigint[]),
    unnest($17::bool[]),
    unnest($18::varchar[])::inet,
    unnest($19::varchar[]),
    unnest($20::varchar[]),
    unnest($21::varchar[]),
    unnest($22::varchar[])
ON CONFLICT (event_id) DO NOTHING`, []any{
		pq.Array(colEventID),
		pq.Array(colDecidedAt),
		pq.Array(colProducerID),
		pq.Array(colSubjectNamespace),
		pq.Array(colSubjectName),
		pq.Array(colSourcePodUID),
		pq.Array(colConnectionID),
		pq.Array(colPhase),
		pq.Array(colMethod),
		pq.Array(colHost),
		pq.Array(colPort),
		pq.Array(colOutcome),
		pq.Array(colReason),
		pq.Array(colBinding),
		pq.Array(colPolicy),
		pq.Array(colRule),
		pq.Array(colSubstituted),
		pq.Array(colAddress),
		pq.Array(colImpersonatedNamespace),
		pq.Array(colImpersonatedName),
		pq.Array(colSubjectIdentity),
		pq.Array(colSubjectIdentityUID),
	}
}

// subjectColumns is a subject as its row stores it: a ServiceAccount's namespace and name, or an
// Identity's name and UID; all four are NULL for a request that never authenticated.
func subjectColumns(subject decision.Subject) (namespace, name, identity, uid *string) {
	switch subject := subject.(type) {
	case nil:
		return nil, nil, nil, nil
	case decision.ServiceAccount:
		return &subject.Namespace, &subject.Name, nil, nil
	case decision.Identity:
		if subject.UID != "" {
			uid = &subject.UID
		}
		return nil, nil, &subject.Name, uid
	default:
		panic(fmt.Sprintf("unknown decision subject %T", subject))
	}
}

// scanRecord reads one row selected as `columns`.
func scanRecord(rows *sql.Rows) (decision.Record, error) {
	var record decision.Record
	var namespace, name, impersonatedNamespace, impersonatedName, identity, uid sql.NullString
	if err := rows.Scan(&record.EventID, &record.At, &record.ProducerID, &namespace, &name, &record.SourcePodUID,
		&record.ConnectionID, &record.Phase, &record.Method, &record.Host, &record.Port, &record.Outcome,
		&record.Reason, &record.Binding, &record.Policy, &record.Rule, &record.Substituted, &record.Address,
		&impersonatedNamespace, &impersonatedName, &identity, &uid); err != nil {
		return decision.Record{}, err
	}
	// The table's constraints admit at most one subject kind per row.
	switch {
	case namespace.Valid && name.Valid:
		record.Subject = decision.ServiceAccount{Namespace: namespace.String, Name: name.String}
	case identity.Valid:
		record.Subject = decision.Identity{Name: identity.String, UID: uid.String}
	}
	if impersonatedNamespace.Valid && impersonatedName.Valid {
		record.Impersonated = &decision.ServiceAccount{Namespace: impersonatedNamespace.String, Name: impersonatedName.String}
	}
	return record, nil
}

// Recent is one subject's retained decisions, oldest first and at most the store's capacity of the
// latest, or -- for a nil subject -- those of refusals that never authenticated. Identity queries
// match UID and any supplied name; an empty UID matches no rows.
func (s *Store) Recent(ctx context.Context, subject decision.Subject) ([]decision.Record, error) {
	ctx, cancel := context.WithTimeout(ctx, database.OperationTimeout)
	defer cancel()
	var where string
	var args []any
	switch subject := subject.(type) {
	case nil:
		where = "subject_namespace IS NULL AND subject_name IS NULL AND subject_identity IS NULL"
	case decision.ServiceAccount:
		where, args = "subject_namespace = $1 AND subject_name = $2", []any{subject.Namespace, subject.Name}
	case decision.Identity:
		where, args = "subject_identity_uid = $1", []any{subject.UID}
		if subject.Name != "" {
			where += " AND subject_identity = $2"
			args = append(args, subject.Name)
		}
	default:
		panic(fmt.Sprintf("unknown decision subject %T", subject))
	}
	args = append(args, time.Now().Add(-s.retention), s.capacity)
	rows, err := s.db.QueryContext(ctx, fmt.Sprintf(
		"SELECT %s FROM egress_decision WHERE %s AND decided_at >= $%d ORDER BY decided_at DESC, event_id DESC LIMIT $%d",
		columns, where, len(args)-1, len(args),
	), args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	records := []decision.Record{}
	for rows.Next() {
		record, err := scanRecord(rows)
		if err != nil {
			return nil, err
		}
		records = append(records, record)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	slices.Reverse(records)
	return records, nil
}

// ByEventIDs reads only the decisions named by committed change notifications. The returned order
// is not meaningful; callers merge records by event identity and decision time.
func (s *Store) ByEventIDs(ctx context.Context, eventIDs []uuid.UUID) ([]decision.Record, error) {
	if len(eventIDs) == 0 {
		return []decision.Record{}, nil
	}
	ctx, cancel := context.WithTimeout(ctx, database.OperationTimeout)
	defer cancel()
	rows, err := s.db.QueryContext(ctx, "SELECT "+columns+" FROM egress_decision WHERE event_id = ANY($1::uuid[])", pq.Array(eventIDs))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	records := make([]decision.Record, 0, len(eventIDs))
	for rows.Next() {
		record, err := scanRecord(rows)
		if err != nil {
			return nil, err
		}
		records = append(records, record)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return records, nil
}

// Readable checks that the history table can be queried without loading a subject window. Watch
// heartbeats use it to retain their history-read health contract at a bounded, shared cost.
func (s *Store) Readable(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, database.OperationTimeout)
	defer cancel()
	var exists bool
	return s.db.QueryRowContext(
		ctx,
		"SELECT EXISTS (SELECT 1 FROM egress_decision WHERE decided_at >= $1 LIMIT 1)",
		time.Now().Add(-s.retention),
	).Scan(&exists)
}

// Cleanup deletes one batch of expired decisions. Fixed-size, SKIP LOCKED batches keep concurrent
// replicas' cleanup bounded and non-exclusive.
func (s *Store) Cleanup(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, database.OperationTimeout)
	defer cancel()
	_, err := s.db.ExecContext(ctx, `
DELETE FROM egress_decision WHERE event_id IN (
    SELECT event_id FROM egress_decision WHERE decided_at < $1
    ORDER BY decided_at, event_id LIMIT $2 FOR UPDATE SKIP LOCKED)`,
		time.Now().Add(-s.retention), cleanupBatch)
	return err
}
