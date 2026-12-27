package migrations

import (
	"bytes"
	"context"
	"database/sql"
	"errors"

	ingresspb "github.com/agentydragon/ducktape/agentplane/history_service/api/session_ingresspb"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	"github.com/agentydragon/ducktape/agentplane/postgres/background"
	"github.com/lib/pq"
	"google.golang.org/protobuf/proto"
)

const executorUIDsName = "session_executor_uids"

// A Runtime compares the full scope of an open executor connection. Leave a
// live owner's address alone and fence new claims until both writes commit.
// Journal maintenance takes the same Session lock before pinning or advancing.
func executorUIDs(limit int) background.Batch[string] {
	return func(ctx context.Context, tx *sql.Tx, after *string) (background.Step[string], error) {
		var step background.Step[string]
		rows, err := tx.QueryContext(ctx, `
			WITH page AS MATERIALIZED (
				SELECT id FROM sampler_session WHERE $1::varchar IS NULL OR id > $1 ORDER BY id LIMIT $2
			), locked AS (
				SELECT s.id FROM page JOIN sampler_session s USING (id)
				JOIN sampler_conversation c ON c.id=s.conversation_id
				FOR UPDATE OF c, s SKIP LOCKED
			)
			SELECT page.id, locked.id IS NOT NULL FROM page LEFT JOIN locked USING (id) ORDER BY page.id`, after, limit)
		if err != nil {
			return step, err
		}
		defer rows.Close()
		var ids pq.StringArray
		for rows.Next() {
			var id string
			var locked bool
			if err := rows.Scan(&id, &locked); err != nil {
				return step, err
			}
			step.Next = &id
			if locked {
				ids = append(ids, id)
			} else {
				step.Skipped++
			}
		}
		if err := rows.Err(); err != nil || len(ids) == 0 {
			return step, err
		}
		// A separate statement sees a first pin committed just before the
		// Session lock. Distinguish an absent pin from one we could not lock.
		data, err := tx.QueryContext(ctx, `
			WITH pins AS (
				SELECT session_id, binding, writer_service_uri FROM sampler_journal_protection
				WHERE session_id=ANY($1::varchar[]) FOR UPDATE SKIP LOCKED
			)
			SELECT s.id, s.source_id, s.configuration,
			       c.owner IS NOT NULL AND (c.lease_until IS NULL OR c.lease_until > clock_timestamp()),
			       p.session_id IS NOT NULL, pins.binding, pins.writer_service_uri
			FROM sampler_session s JOIN sampler_conversation c ON c.id=s.conversation_id
			LEFT JOIN sampler_journal_protection p ON p.session_id=s.id
			LEFT JOIN pins ON pins.session_id=s.id
			WHERE s.id=ANY($1::varchar[]) ORDER BY s.id`, ids)
		if err != nil {
			return step, err
		}
		defer data.Close()
		var changes []executorChange
		var size int
		for size < 2<<20 && data.Next() {
			var u executorChange
			var source string
			var owned, pinned bool
			var writer sql.NullString
			if err := data.Scan(&u.id, &source, &u.before, &owned, &pinned, &u.pin, &writer); err != nil {
				return step, err
			}
			// Return any unvisited suffix (including skipped keys) to the
			// next page. Always make progress on a single large configuration.
			size += len(u.before) + len(u.pin)
			if size >= 2<<20 {
				step.Next = &u.id
			}
			if pinned && !writer.Valid {
				step.Skipped++
				continue
			}
			if err := u.prepare(source, writer.String); err != nil {
				return step, err
			}
			if u.after != nil {
				if owned {
					step.Skipped++
					continue
				}
				changes = append(changes, u)
			}
		}
		if err := errors.Join(data.Err(), data.Close()); err != nil {
			return step, err
		}
		for _, u := range changes {
			if err := u.apply(ctx, tx); err != nil {
				return step, err
			}
			step.Rows++
		}
		return step, nil
	}
}

type executorChange struct {
	id               string
	before, after    []byte
	pin, replacement []byte
}

func (u *executorChange) prepare(source, writer string) error {
	c, err := checkedConfiguration(u.id, u.before)
	if err != nil {
		return err
	}
	if source == "" || c.Spec.Placement.GetCentralSamplerV1().ExecutorEnvironmentUid == "" {
		return errors.New("missing journal source or unfinished sampler placement migration")
	}
	target := c.Executor.Target
	encoder := proto.MarshalOptions{Deterministic: true}
	expected := &ingresspb.SamplerJournalBinding{
		SessionId: u.id, SourceId: source, ExecutionIdentity: c.ExecutionIdentity, Executor: target,
	}
	if u.pin != nil {
		var binding ingresspb.SamplerJournalBinding
		if writer != peertls.CentralSamplerURI || proto.Unmarshal(u.pin, &binding) != nil || !proto.Equal(&binding, expected) {
			return errors.New("sampler executor migration found a conflicting History pin")
		}
		// As with configuration, reject duplicate fields merged by decoding.
		wire, err := encoder.Marshal(&binding)
		if err != nil || !bytes.Equal(wire, u.pin) {
			return errors.New("sampler History pin does not round-trip exactly")
		}
	}
	if target.Name == "" {
		return nil // checkedConfiguration already ruled out orphaned namespace or owner.
	}
	c.Executor.Owner = nil
	target.Namespace, target.Name = "", ""
	u.after, err = encoder.Marshal(c)
	if err == nil && u.pin != nil {
		// expected shares the verified target with c. No other pin field changes.
		u.replacement, err = encoder.Marshal(expected)
	}
	return err
}

func (u executorChange) apply(ctx context.Context, tx *sql.Tx) error {
	update := func(query string, before, after []byte) error {
		result, err := tx.ExecContext(ctx, query, u.id, before, after)
		if err != nil {
			return err
		}
		if n, err := result.RowsAffected(); err != nil || n != 1 {
			return errors.New("sampler executor or History pin changed during migration")
		}
		return nil
	}
	if err := update("UPDATE sampler_session SET configuration=$3 WHERE id=$1 AND configuration=$2", u.before, u.after); err != nil {
		return err
	}
	if u.pin != nil {
		return update("UPDATE sampler_journal_protection SET binding=$3 WHERE session_id=$1 AND binding=$2", u.pin, u.replacement)
	}
	return nil
}
