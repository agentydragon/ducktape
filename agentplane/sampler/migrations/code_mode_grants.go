package migrations

import (
	"context"
	"database/sql"
	"fmt"
	"log/slog"

	"github.com/agentydragon/ducktape/agentplane/postgres"
	"github.com/lib/pq"
)

func grantCodeModeSupervisor(ctx context.Context, db *sql.DB, lockID int64, role string) error {
	return postgres.Transaction(ctx, db, sql.TxOptions{}, func(tx *sql.Tx) error {
		// GRANT changes PostgreSQL's catalog. Serialize concurrent startup
		// grants and schema changes with the migration's advisory lock.
		if _, err := tx.ExecContext(ctx, "SELECT pg_advisory_xact_lock($1)", lockID); err != nil {
			return fmt.Errorf("lock Code Mode supervisor grants: %w", err)
		}
		var exists bool
		if err := tx.QueryRowContext(ctx, "SELECT EXISTS (SELECT FROM pg_roles WHERE rolname=$1)", role).Scan(&exists); err != nil {
			return fmt.Errorf("check for Code Mode supervisor role: %w", err)
		}
		if !exists {
			slog.WarnContext(ctx, "configured Code Mode supervisor database role is missing", "role", role)
			return nil
		}
		// The supervisor claims and finishes existing cells. The Sampler alone
		// creates cells, records tool results, advances the read cursor and
		// retires results. The supervisor never needs the Session transcript.
		const grants = `
		REVOKE ALL PRIVILEGES ON TABLE public.code_mode_catalog, public.code_mode_cell,
			public.code_mode_cell_event, public.code_mode_call_result, public.code_mode_call_intent,
			public.code_mode_value FROM %[1]s;
		GRANT USAGE ON SCHEMA public TO %[1]s;
		GRANT SELECT (digest, tools) ON public.code_mode_catalog TO %[1]s;
		GRANT SELECT (session_id, cell_id, catalog_digest, start_proto, created_at, claimed_at,
			finished_at, cancel_requested, lease_holder, lease_until, last_event_seq, unread_output_bytes),
			UPDATE (claimed_at, supervisor_incarnation, lease_holder, lease_until, finished_at,
			last_event_seq, unread_output_bytes) ON public.code_mode_cell TO %[1]s;
		GRANT INSERT (session_id, cell_id, seq, kind, event_proto) ON public.code_mode_cell_event TO %[1]s;
		GRANT SELECT (session_id, cell_id, seq, result_proto) ON public.code_mode_call_result TO %[1]s;
		GRANT SELECT (session_id, key, value), INSERT (session_id, key, value),
			UPDATE (value) ON public.code_mode_value TO %[1]s;
		`
		if _, err := tx.ExecContext(ctx, fmt.Sprintf(grants, pq.QuoteIdentifier(role))); err != nil {
			return fmt.Errorf("grant Code Mode supervisor access: %w", err)
		}
		return nil
	})
}
