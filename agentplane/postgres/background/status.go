package background

import (
	"cmp"
	"context"
	"database/sql"
	"fmt"
	"slices"
	"time"

	"github.com/lib/pq"
)

// Status is a Set's stored progress and whether a Runner with the given limit would pause now.
type Status struct {
	// Pause is nil when no migrations are unfinished or batches may run.
	Pause      *Pause
	Migrations []MigrationStatus
}

// Pause is the replication health condition that holds batches back.
type Pause struct {
	// LosingSlots names the slots whose wal_status is unreserved or lost. When it is empty, the most WAL a slot
	// retains, RetainedWAL, is over the limit.
	LosingSlots []string
	RetainedWAL int64
}

func (p *Pause) reason() string {
	if len(p.LosingSlots) > 0 {
		return "replication slot is losing or has lost WAL"
	}
	return "replication slot retains too much WAL"
}

// MigrationStatus is one enqueued migration's row.
type MigrationStatus struct {
	Name     string
	Pass     int32
	RowsDone int64
	// Cursor is the last committed batch's cursor as JSON; nil at the start of a pass.
	Cursor []byte
	State  MigrationState
	// UnknownToReplica means this Set has no batch registered for the stored name.
	UnknownToReplica bool
}

// MigrationState is one of Waiting, Running, Failing or Finished.
type MigrationState interface{ migrationState() }

// Waiting is an unfinished migration that no replica holds.
type Waiting struct{}

// Running is a migration whose lease a replica holds.
type Running struct{}

// Failing is a migration whose latest batch failed. The Runner retries it, and a committed batch clears Error.
type Failing struct{ Error string }

// Finished is a migration whose last pass left no rows behind.
type Finished struct{ At time.Time }

func (Waiting) migrationState()  {}
func (Running) migrationState()  {}
func (Failing) migrationState()  {}
func (Finished) migrationState() {}

// Status reads every enqueued migration in the order the Runner drives them; rows this Set does not register come
// last, by name. maxRetainedWAL is the Runner's limit (Options.MaxRetainedWAL).
func (s Set) Status(ctx context.Context, db *sql.DB, maxRetainedWAL int64) (Status, error) {
	if err := s.validate(); err != nil {
		return Status{}, err
	}
	rows, err := db.QueryContext(ctx, fmt.Sprintf(`SELECT name, pass, rows_done, cursor::text, finished_at, last_error,
		COALESCE(lease_until > clock_timestamp(), false) FROM %s`, pq.QuoteIdentifier(s.Table)))
	if err != nil {
		return Status{}, err
	}
	defer rows.Close()
	var migrations []MigrationStatus
	var unfinished bool
	for rows.Next() {
		var m MigrationStatus
		var cursor, lastError sql.NullString
		var finishedAt sql.NullTime
		var leased bool
		if err := rows.Scan(&m.Name, &m.Pass, &m.RowsDone, &cursor, &finishedAt, &lastError, &leased); err != nil {
			return Status{}, err
		}
		if cursor.Valid {
			m.Cursor = []byte(cursor.String)
		}
		unfinished = unfinished || !finishedAt.Valid
		switch {
		case finishedAt.Valid:
			m.State = Finished{At: finishedAt.Time}
		case lastError.Valid:
			m.State = Failing{Error: lastError.String}
		case leased:
			m.State = Running{}
		default:
			m.State = Waiting{}
		}
		migrations = append(migrations, m)
	}
	if err := rows.Err(); err != nil {
		return Status{}, err
	}
	positions := make(map[string]int, len(s.Migrations))
	for i, migration := range s.Migrations {
		positions[migration.Name] = i
	}
	for i := range migrations {
		_, known := positions[migrations[i].Name]
		migrations[i].UnknownToReplica = !known
	}
	order := func(m MigrationStatus) int {
		if m.UnknownToReplica {
			return len(s.Migrations)
		}
		return positions[m.Name]
	}
	slices.SortFunc(migrations, func(a, b MigrationStatus) int {
		return cmp.Or(cmp.Compare(order(a), order(b)), cmp.Compare(a.Name, b.Name))
	})
	result := Status{Migrations: migrations}
	if unfinished {
		result.Pause, err = checkPause(ctx, db, maxRetainedWAL)
		if err != nil {
			return Status{}, err
		}
	}
	return result, nil
}

// checkPause reports whether replication health requires batches to wait.
func checkPause(ctx context.Context, db *sql.DB, maxRetainedWAL int64) (*Pause, error) {
	var p Pause
	// pg_replication_slots is readable without privileges; it lists every slot in the cluster. A lost slot's
	// restart_lsn is NULL, so only its wal_status shows that its replica or subscriber can no longer catch up.
	if err := db.QueryRowContext(ctx, `SELECT COALESCE(max(pg_wal_lsn_diff(pg_current_wal_lsn(), restart_lsn)), 0)::bigint,
		COALESCE(array_agg(slot_name::text ORDER BY slot_name) FILTER (WHERE wal_status IN ('unreserved', 'lost')), '{}')
		FROM pg_replication_slots`).Scan(&p.RetainedWAL, (*pq.StringArray)(&p.LosingSlots)); err != nil {
		return nil, fmt.Errorf("check replication slots: %w", err)
	}
	if len(p.LosingSlots) == 0 && p.RetainedWAL <= maxRetainedWAL {
		return nil, nil
	}
	return &p, nil
}
