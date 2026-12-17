package recordstore

import (
	"context"
	"time"
)

const reportChannel = "runtime_report_changes"

type ReportTiming struct {
	Interval  time.Duration
	Timeout   time.Duration
	Retention time.Duration
}

func DefaultReportTiming() ReportTiming {
	return ReportTiming{Interval: 5 * time.Second, Timeout: 30 * time.Second, Retention: 5 * time.Minute}
}

type RuntimeReport struct {
	Snapshot []byte
	Received time.Time
	Stale    bool
}

func (s *Store) SubscribeReports() (<-chan struct{}, func(), error) {
	return s.changes.Subscribe(reportChannel)
}

// Register only a newer stream. Subsequent frames must still own a live row;
// neither a late heartbeat nor a late disconnect may affect a replacement.
func (s *Store) WriteReport(ctx context.Context, id string, generation uint64, first bool, snapshot []byte, timing ReportTiming) (bool, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	args := []any{id, generation, snapshot}
	query := `UPDATE runtime_report SET received_at=clock_timestamp(),snapshot=$3
 WHERE replica_id=$1 AND generation=$2 AND NOT disconnected
 AND received_at > clock_timestamp() - make_interval(secs => $4)`
	if first {
		query = `INSERT INTO runtime_report(replica_id,generation,snapshot) VALUES($1,$2,$3)
 ON CONFLICT(replica_id) DO UPDATE SET generation=excluded.generation,
 received_at=clock_timestamp(), snapshot=excluded.snapshot, disconnected=false
 WHERE runtime_report.generation<excluded.generation`
	} else {
		args = append(args, timing.Timeout.Seconds())
	}
	result, err := tx.ExecContext(ctx, query, args...)
	if err != nil {
		return false, err
	}
	n, err := result.RowsAffected()
	if err != nil || n == 0 {
		return false, err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM runtime_report WHERE received_at <= now() - make_interval(secs => $1)`, timing.Retention.Seconds()); err != nil {
		return false, err
	}
	if _, err := tx.ExecContext(ctx, `SELECT pg_notify($1,'')`, reportChannel); err != nil {
		return false, err
	}
	return true, tx.Commit()
}

func (s *Store) DisconnectReport(ctx context.Context, id string, generation uint64) error {
	_, err := s.db.ExecContext(ctx, `WITH changed AS (
 UPDATE runtime_report SET disconnected=true WHERE replica_id=$1 AND generation=$2 RETURNING replica_id
 ) SELECT pg_notify($3,'') FROM changed`, id, generation, reportChannel)
	return err
}

func (s *Store) RuntimeReports(ctx context.Context, timing ReportTiming) ([]RuntimeReport, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT snapshot,received_at,
 disconnected OR received_at <= now() - make_interval(secs => $1)
 FROM runtime_report WHERE received_at > now() - make_interval(secs => $2) ORDER BY replica_id`, timing.Timeout.Seconds(), timing.Retention.Seconds())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var reports []RuntimeReport
	for rows.Next() {
		var r RuntimeReport
		if err := rows.Scan(&r.Snapshot, &r.Received, &r.Stale); err != nil {
			return nil, err
		}
		reports = append(reports, r)
	}
	return reports, rows.Err()
}
