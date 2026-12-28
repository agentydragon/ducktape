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

	"github.com/agentydragon/ducktape/agentplane/egress/internal/decision"
	"github.com/agentydragon/ducktape/agentplane/egress/internal/history/sqlcdb"
	"github.com/agentydragon/ducktape/agentplane/postgres"
	"github.com/google/uuid"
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

// Store is the decision table. Appends are idempotent on the event ID, so a write whose
// acknowledgement was lost can simply be sent again.
type Store struct {
	queries          *sqlcdb.Queries
	db               *sql.DB
	operationTimeout time.Duration
	retention        time.Duration
	capacity         int
}

// Window is the per-subject visible history bound used by Recent and decision watches.
type Window struct {
	Retention time.Duration
	Capacity  int
}

// NewStore reads and keeps decisions for `retention`, returning at most `capacity` per read.
func NewStore(db *sql.DB, retention time.Duration, capacity int, operationTimeout time.Duration) (*Store, error) {
	if operationTimeout <= 0 {
		return nil, fmt.Errorf("database operation timeout must be positive")
	}
	if retention <= 0 || capacity < 1 || capacity > MaxCapacity {
		return nil, fmt.Errorf("positive retention and capacity between 1 and %d required: %v, %d", MaxCapacity, retention, capacity)
	}
	return &Store{db: db, queries: sqlcdb.New(db), retention: retention, capacity: capacity, operationTimeout: operationTimeout}, nil
}

// Window reports the retention and capacity the store applies to every subject read.
func (s *Store) Window() Window { return Window{Retention: s.retention, Capacity: s.capacity} }

// Append stores the records and notifies listening replicas, in one transaction.
func (s *Store) Append(ctx context.Context, records []decision.Record) error {
	if len(records) == 0 {
		return nil
	}
	return s.write(ctx, func(ctx context.Context, tx *sql.Tx, q *sqlcdb.Queries) error {
		for chunk := range slices.Chunk(records, appendChunk) {
			if err := appendRecords(ctx, q, chunk); err != nil {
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
	return s.write(ctx, func(ctx context.Context, tx *sql.Tx, q *sqlcdb.Queries) error {
		if err := appendRecords(ctx, q, []decision.Record{record}); err != nil {
			return err
		}
		return q.DeleteProbe(ctx, record.EventID)
	})
}

func (s *Store) write(ctx context.Context, write func(context.Context, *sql.Tx, *sqlcdb.Queries) error) error {
	ctx, cancel := context.WithTimeout(ctx, s.operationTimeout)
	defer cancel()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	// Require PostgreSQL to flush WAL before acknowledging the commit, even with a session
	// default of synchronous_commit=off. Replication durability follows the server configuration.
	q := s.queries.WithTx(tx)
	if err := q.SyncCommit(ctx); err != nil {
		return err
	}
	if err := write(ctx, tx, q); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	return ctx.Err()
}

func appendRecords(ctx context.Context, q *sqlcdb.Queries, records []decision.Record) error {
	if len(records) != 1 {
		return q.AppendDecisions(ctx, batchParams(records))
	}
	return q.AppendDecision(ctx, decisionParams(records[0]))
}

func decisionParams(r decision.Record) sqlcdb.AppendDecisionParams {
	namespace, name, identity, uid := subjectColumns(r.Subject)
	row := sqlcdb.AppendDecisionParams{
		EventID: r.EventID, DecidedAt: r.At, ProducerID: r.ProducerID, SubjectNamespace: namespace, SubjectName: name,
		SourcePodUID: r.SourcePodUID, ConnectionID: r.ConnectionID, Phase: r.Phase, Method: r.Method, Host: r.Host,
		Port: r.Port, Outcome: r.Outcome, Reason: r.Reason, Binding: r.Binding, Policy: r.Policy,
		Rule: r.Rule, Substituted: r.Substituted, Address: r.Address, SubjectIdentity: identity, SubjectIdentityUID: uid,
	}
	if a := r.Impersonated; a != nil {
		row.ImpersonatedNamespace, row.ImpersonatedName = &a.Namespace, &a.Name
	}
	return row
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
		return nil, nil, &subject.Name, &subject.UID
	default:
		panic(fmt.Sprintf("unknown decision subject %T", subject))
	}
}

func decisions(rows []sqlcdb.EgressDecision) ([]decision.Record, error) {
	records := make([]decision.Record, len(rows))
	for i, r := range rows {
		record := decision.Record{
			EventID: r.EventID, At: r.DecidedAt, ProducerID: r.ProducerID, SourcePodUID: r.SourcePodUID,
			ConnectionID: r.ConnectionID, Phase: r.Phase, Method: r.Method, Host: r.Host, Port: r.Port,
			Outcome: r.Outcome, Reason: r.Reason, Binding: r.Binding, Policy: r.Policy,
			Rule: r.Rule, Substituted: r.Substituted, Address: r.Address,
		}
		switch {
		case r.SubjectNamespace != nil && r.SubjectName != nil:
			record.Subject = decision.ServiceAccount{Namespace: *r.SubjectNamespace, Name: *r.SubjectName}
		case r.SubjectIdentity != nil:
			if r.SubjectIdentityUID == nil {
				return nil, fmt.Errorf("decision %s names Identity %q without a UID", r.EventID, *r.SubjectIdentity)
			}
			record.Subject = decision.Identity{Name: *r.SubjectIdentity, UID: *r.SubjectIdentityUID}
		}
		if r.ImpersonatedNamespace != nil && r.ImpersonatedName != nil {
			record.Impersonated = &decision.ServiceAccount{Namespace: *r.ImpersonatedNamespace, Name: *r.ImpersonatedName}
		}
		records[i] = record
	}
	return records, nil
}

// Recent is one subject's retained decisions, oldest first and at most the store's capacity of the
// latest, or -- for a nil subject -- those of refusals that never authenticated. Identity queries
// match UID and any supplied name; an empty UID matches no rows.
func (s *Store) Recent(ctx context.Context, subject decision.Subject) ([]decision.Record, error) {
	ctx, cancel := context.WithTimeout(ctx, s.operationTimeout)
	defer cancel()
	q := s.queries
	since, capacity := time.Now().Add(-s.retention), int32(s.capacity)
	var rows []sqlcdb.EgressDecision
	var err error
	switch subject := subject.(type) {
	case nil:
		rows, err = q.RecentAnonymous(ctx, since, capacity)
	case decision.ServiceAccount:
		rows, err = q.RecentAccount(ctx, sqlcdb.RecentAccountParams{SubjectNamespace: &subject.Namespace, SubjectName: &subject.Name, Since: since, Capacity: capacity})
	case decision.Identity:
		rows, err = q.RecentIdentity(ctx, sqlcdb.RecentIdentityParams{SubjectIdentityUID: &subject.UID, Name: subject.Name, Since: since, Capacity: capacity})
	default:
		panic(fmt.Sprintf("unknown decision subject %T", subject))
	}
	if err != nil {
		return nil, err
	}
	records, err := decisions(rows)
	if err != nil {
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
	ctx, cancel := context.WithTimeout(ctx, s.operationTimeout)
	defer cancel()
	rows, err := s.queries.DecisionsByID(ctx, eventIDs)
	if err != nil {
		return nil, err
	}
	return decisions(rows)
}

// Readable checks that the history table can be queried without loading a subject window. Watch
// heartbeats use it to retain their history-read health contract at a bounded, shared cost.
func (s *Store) Readable(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, s.operationTimeout)
	defer cancel()
	_, err := s.queries.Readable(ctx, time.Now().Add(-s.retention))
	return err
}

// Cleanup deletes one batch of expired decisions. Fixed-size, SKIP LOCKED batches keep concurrent
// replicas' cleanup bounded and non-exclusive.
func (s *Store) Cleanup(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, s.operationTimeout)
	defer cancel()
	return s.queries.Cleanup(ctx, time.Now().Add(-s.retention), cleanupBatch)
}

func batchParams(records []decision.Record) sqlcdb.AppendDecisionsParams {
	b := sqlcdb.AppendDecisionsParams{
		EventID:               make([]uuid.UUID, len(records)),
		DecidedAt:             make([]time.Time, len(records)),
		ProducerID:            make([]uuid.UUID, len(records)),
		SubjectNamespace:      make([]*string, len(records)),
		SubjectName:           make([]*string, len(records)),
		SourcePodUID:          make([]*string, len(records)),
		ConnectionID:          make([]string, len(records)),
		Phase:                 make([]string, len(records)),
		Method:                make([]string, len(records)),
		Host:                  make([]string, len(records)),
		Port:                  make([]int32, len(records)),
		Outcome:               make([]string, len(records)),
		Reason:                make([]*string, len(records)),
		Binding:               make([]*string, len(records)),
		Policy:                make([]*string, len(records)),
		Rule:                  make([]*int, len(records)),
		Substituted:           make([]bool, len(records)),
		Address:               make([]*string, len(records)),
		ImpersonatedNamespace: make([]*string, len(records)),
		ImpersonatedName:      make([]*string, len(records)),
		SubjectIdentity:       make([]*string, len(records)),
		SubjectIdentityUID:    make([]*string, len(records)),
	}
	for i := range records {
		r := decisionParams(records[i])
		b.EventID[i], b.DecidedAt[i], b.ProducerID[i] = r.EventID, r.DecidedAt, r.ProducerID
		b.SubjectNamespace[i], b.SubjectName[i], b.SubjectIdentity[i], b.SubjectIdentityUID[i] = r.SubjectNamespace, r.SubjectName, r.SubjectIdentity, r.SubjectIdentityUID
		b.SourcePodUID[i], b.ConnectionID[i] = r.SourcePodUID, r.ConnectionID
		b.Phase[i], b.Method[i], b.Host[i], b.Port[i] = string(r.Phase), r.Method, r.Host, int32(r.Port)
		b.Outcome[i], b.Reason[i] = string(r.Outcome), (*string)(r.Reason)
		b.Binding[i], b.Policy[i], b.Rule[i] = r.Binding, r.Policy, r.Rule
		b.Substituted[i], b.Address[i] = r.Substituted, r.Address
		b.ImpersonatedNamespace[i], b.ImpersonatedName[i] = r.ImpersonatedNamespace, r.ImpersonatedName
	}
	return b
}
