package migrations

import (
	"bytes"
	"context"
	"database/sql"
	"errors"

	"github.com/agentydragon/ducktape/agentplane/canonicaluuid"
	ingresspb "github.com/agentydragon/ducktape/agentplane/history_service/api/session_ingresspb"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	"github.com/agentydragon/ducktape/agentplane/postgres/background"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/sessionconfig"
	"github.com/lib/pq"
	"google.golang.org/protobuf/proto"
)

const (
	executorUIDsName  = "session_executor_uids"
	executorPageBytes = 2 << 20
)

// Serving writers cannot restore a legacy address. Validate the whole page
// from one snapshot, but never let a busy UID-only Session force another pass.
func executorCandidates(ctx context.Context, tx *sql.Tx, after *string, limit int) (background.Step[string], pq.StringArray, error) {
	var step background.Step[string]
	rows, err := tx.QueryContext(ctx, `
		SELECT s.id, s.source_id, s.configuration, p.binding, p.writer_service_uri
		FROM sampler_executor_selection a JOIN sampler_session s ON s.id=a.session_id
		LEFT JOIN sampler_journal_protection p ON p.session_id=s.id
		WHERE $1::varchar IS NULL OR s.id > $1 ORDER BY s.id LIMIT $2`, after, limit)
	if err != nil {
		return step, nil, err
	}
	defer rows.Close()
	var ids pq.StringArray
	var size int
	for size < executorPageBytes && rows.Next() {
		var u executorChange
		var source string
		var writer sql.NullString
		if err := rows.Scan(&u.id, &source, &u.before, &u.pin, &writer); err != nil {
			return step, nil, err
		}
		c, err := u.validate(source, writer.String)
		if err != nil {
			return step, nil, err
		}
		if c.Executor.Target.Name != "" {
			ids = append(ids, u.id)
		}
		step.Next = &u.id
		size += len(u.before) + len(u.pin)
	}
	return step, ids, errors.Join(rows.Err(), rows.Close())
}

// A Runtime compares the full scope of an open executor connection. Leave a
// live owner's address alone and fence new claims until both writes commit.
// Journal maintenance takes the same Session lock before pinning or advancing.
func executorUIDs(limit int) background.Batch[string] {
	return func(ctx context.Context, tx *sql.Tx, after *string) (background.Step[string], error) {
		step, candidates, err := executorCandidates(ctx, tx, after, limit)
		if err != nil || len(candidates) == 0 {
			return step, err
		}
		return migrateExecutorCandidates(ctx, tx, step, candidates)
	}
}

const executorUIDsHistoricalName = "session_executor_uids_historical"

// executorUIDsHistorical rewrites legacy executors in sessions with no live
// executor selection. There is no serving owner to fence, but a History pin
// written by another writer is still refused, as in executorUIDs.
func executorUIDsHistorical(limit int) background.Batch[string] {
	return func(ctx context.Context, tx *sql.Tx, after *string) (background.Step[string], error) {
		step, candidates, err := executorHistoricalCandidates(ctx, tx, after, limit)
		if err != nil || len(candidates) == 0 {
			return step, err
		}
		return migrateExecutorHistorical(ctx, tx, step, candidates)
	}
}

func executorHistoricalCandidates(ctx context.Context, tx *sql.Tx, after *string, limit int) (background.Step[string], pq.StringArray, error) {
	var step background.Step[string]
	rows, err := tx.QueryContext(ctx, `
		SELECT s.id, s.source_id, s.configuration, p.binding, p.writer_service_uri
		FROM sampler_session s
		LEFT JOIN sampler_journal_protection p ON p.session_id=s.id
		WHERE NOT EXISTS (SELECT 1 FROM sampler_executor_selection a WHERE a.session_id = s.id)
		  AND ($1::varchar IS NULL OR s.id > $1) ORDER BY s.id LIMIT $2`, after, limit)
	if err != nil {
		return step, nil, err
	}
	defer rows.Close()
	var ids pq.StringArray
	var size int
	for size < executorPageBytes && rows.Next() {
		var u executorChange
		var source string
		var writer sql.NullString
		if err := rows.Scan(&u.id, &source, &u.before, &u.pin, &writer); err != nil {
			return step, nil, err
		}
		c, err := u.validate(source, writer.String)
		if err != nil {
			return step, nil, err
		}
		if c.Executor.Target.Name != "" {
			ids = append(ids, u.id)
		}
		step.Next = &u.id
		size += len(u.before) + len(u.pin)
	}
	return step, ids, errors.Join(rows.Err(), rows.Close())
}

func migrateExecutorHistorical(ctx context.Context, tx *sql.Tx, step background.Step[string], candidates pq.StringArray) (background.Step[string], error) {
	var ids pq.StringArray
	err := tx.QueryRowContext(ctx, `
	SELECT ARRAY(
		SELECT s.id FROM sampler_session s JOIN sampler_conversation c ON c.id=s.conversation_id
		WHERE s.id=ANY($1::varchar[]) FOR UPDATE OF c, s SKIP LOCKED
	)`, candidates).Scan(&ids)
	step.Skipped = int64(len(candidates) - len(ids))
	if err != nil || len(ids) == 0 {
		return step, err
	}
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
	for size < executorPageBytes && data.Next() {
		var u executorChange
		var source string
		var owned, pinned bool
		var writer sql.NullString
		if err := data.Scan(&u.id, &source, &u.before, &owned, &pinned, &u.pin, &writer); err != nil {
			return step, err
		}
		size += len(u.before) + len(u.pin)
		if size >= executorPageBytes {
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
		if err := u.applyWrites(ctx, tx); err != nil {
			return step, err
		}
		step.Rows++
	}
	return step, nil
}

// The first scan supplies only keys. Derive both writes from the latest
// configuration and pin after acquiring the serving writers' locks.
func migrateExecutorCandidates(ctx context.Context, tx *sql.Tx, step background.Step[string], candidates pq.StringArray) (background.Step[string], error) {
	var ids pq.StringArray
	err := tx.QueryRowContext(ctx, `
	SELECT ARRAY(
		SELECT s.id FROM sampler_session s JOIN sampler_conversation c ON c.id=s.conversation_id
		WHERE s.id=ANY($1::varchar[]) FOR UPDATE OF c, s SKIP LOCKED
	)`, candidates).Scan(&ids)
	step.Skipped = int64(len(candidates) - len(ids))
	if err != nil || len(ids) == 0 {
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
	for size < executorPageBytes && data.Next() {
		var u executorChange
		var source string
		var owned, pinned bool
		var writer sql.NullString
		if err := data.Scan(&u.id, &source, &u.before, &owned, &pinned, &u.pin, &writer); err != nil {
			return step, err
		}
		// A configuration or pin could have grown since the scan.
		// Leave any unvisited suffix for the next page.
		size += len(u.before) + len(u.pin)
		if size >= executorPageBytes {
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

type executorChange struct {
	id               string
	before, after    []byte
	pin, replacement []byte
	reviewed         *ingresspb.SamplerJournalBinding
}

func checkedConfiguration(id string, stored []byte) (*sessionconfig.Configuration, error) {
	var c sessionconfig.Configuration
	if err := proto.Unmarshal(stored, &c); err != nil || id == "" || c.SessionId != id {
		return nil, errors.New("invalid sampler configuration or Session key")
	}
	p := c.GetSpec().GetPlacement()
	central := p.GetCentralSamplerV1()
	uid := central.GetExecutorEnvironmentUid()
	target := c.GetExecutor().GetTarget()
	// Accept legacy executors as input: the migration rewrites them. A
	// legacy address must still agree with its target, as the old
	// ValidExecutor required.
	if target.GetNamespace() == "" {
		if c.GetExecutor().GetOwner() != nil {
			return nil, errors.New("invalid central placement or conflicting executor")
		}
	} else if c.GetExecutor().GetOwner() == nil || target.GetName() == "" || c.GetExecutor().GetOwner().GetNamespace() != target.GetNamespace() || c.GetExecutor().GetOwner().GetName() != target.GetName() {
		return nil, errors.New("invalid central placement or conflicting executor")
	}
	if central == nil || !canonicaluuid.Valid(uid) || uid != target.GetUid() {
		return nil, errors.New("invalid central placement or conflicting executor")
	}
	if c.GetExecutionIdentity().GetName() == "" || c.GetExecutionIdentity().GetUid() == "" {
		return nil, errors.New("missing sampler execution Identity")
	}
	for _, m := range []proto.Message{&c, c.Spec, p, central, c.Executor, target, c.Executor.Owner, c.ExecutionIdentity} {
		if len(m.ProtoReflect().GetUnknown()) != 0 {
			return nil, errors.New("unknown sampler configuration fields")
		}
	}

	// Require a lossless round trip through the sampler's writer before any
	// edit. Unmarshal alone can merge repeated fields or hide a second oneof.
	encoder := proto.MarshalOptions{Deterministic: true}
	original, err := encoder.Marshal(&c)
	if err != nil || !bytes.Equal(original, stored) {
		return nil, errors.New("sampler configuration does not round-trip exactly")
	}
	return &c, nil
}

func executorBinding(c *sessionconfig.Configuration, source string) *ingresspb.SamplerJournalBinding {
	return &ingresspb.SamplerJournalBinding{
		SessionId: c.SessionId, SourceId: source, ExecutionIdentity: c.ExecutionIdentity, Executor: c.Executor.Target,
	}
}

func (u executorChange) validate(source, writer string) (*sessionconfig.Configuration, error) {
	c, err := checkedConfiguration(u.id, u.before)
	if err != nil {
		return nil, err
	}
	if source == "" {
		return nil, errors.New("missing journal source")
	}
	if u.pin != nil {
		var binding ingresspb.SamplerJournalBinding
		if writer != peertls.CentralSamplerURI || proto.Unmarshal(u.pin, &binding) != nil || !proto.Equal(&binding, executorBinding(c, source)) {
			return nil, errors.New("sampler executor migration found a conflicting History pin")
		}
		// As with configuration, reject duplicate fields merged by decoding.
		wire, err := proto.MarshalOptions{Deterministic: true}.Marshal(&binding)
		if err != nil || !bytes.Equal(wire, u.pin) {
			return nil, errors.New("sampler History pin does not round-trip exactly")
		}
	}
	return c, nil
}

func (u *executorChange) prepare(source, writer string) error {
	c, err := u.validate(source, writer)
	if err != nil || c.Executor.Target.Name == "" {
		return err
	}
	u.reviewed = proto.CloneOf(executorBinding(c, source))
	c.Executor.Owner = nil
	c.Executor.Target.Namespace, c.Executor.Target.Name = "", ""
	encoder := proto.MarshalOptions{Deterministic: true}
	u.after, err = encoder.Marshal(c)
	if err == nil && u.pin != nil {
		u.replacement, err = encoder.Marshal(executorBinding(c, source))
	}
	return err
}

func (u executorChange) apply(ctx context.Context, tx *sql.Tx) error {
	// Consume the exact reviewed address in the same transaction as both
	// writes. A rebind may change the incarnation but never these fields.
	if err := u.consumeSelection(ctx, tx); err != nil {
		return err
	}
	return u.applyWrites(ctx, tx)
}

func (u executorChange) consumeSelection(ctx context.Context, tx *sql.Tx) error {
	r := u.reviewed
	result, err := tx.ExecContext(ctx, `
		DELETE FROM sampler_executor_selection
		WHERE session_id=$1 AND source_id=$2 AND identity_name=$3 AND identity_uid=$4
		  AND environment_uid=$5 AND environment_name=$6 AND environment_namespace=$7`,
		r.SessionId, r.SourceId, r.ExecutionIdentity.Name, r.ExecutionIdentity.Uid,
		r.Executor.Uid, r.Executor.Name, r.Executor.Namespace)
	if err != nil {
		return err
	}
	if n, err := result.RowsAffected(); err != nil || n != 1 {
		return errors.New("sampler executor no longer matches the reviewed selection")
	}
	return nil
}

func (u executorChange) applyWrites(ctx context.Context, tx *sql.Tx) error {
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
