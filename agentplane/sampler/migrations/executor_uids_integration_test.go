package migrations

import (
	"context"
	"database/sql"
	"strings"
	"testing"
	"time"

	ingresspb "github.com/agentydragon/ducktape/agentplane/history_service/api/session_ingresspb"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	"github.com/agentydragon/ducktape/agentplane/postgres/background"
	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"
	sessionpb "github.com/agentydragon/ducktape/agentplane/proto/session"
	"github.com/agentydragon/ducktape/agentplane/proto/sessionplacement"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/sessionconfig"
	"github.com/agentydragon/ducktape/agentplane/testing/postgres"
	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/proto"
)

var testOptions = background.Options{Lease: time.Minute, LockTimeout: time.Second, Poll: time.Second, MaxRetainedWAL: 1 << 30}

const executorUID = "11111111-1111-4111-8111-111111111111"

func placementConfiguration(id string) *sessionconfig.Configuration {
	p := sessionplacement.ForHarness(sessionpb.Harness_HARNESS_CENTRAL_SAMPLER, "")
	p.GetCentralSamplerV1().ProtoReflect().SetUnknown(nestedExecutor("worker", executorUID, nil))
	return &sessionconfig.Configuration{
		SessionId: id, Spec: &sessionpb.SessionSpec{Placement: p, Cwd: "/workspace", Instructions: "retain exactly\n"},
		Executor:               &identitypb.SandboxDestination{Target: &identitypb.EnvironmentTarget{Name: "worker", Uid: executorUID}},
		ExecutionIdentity:      &identitypb.Identity{Name: "agent", Uid: "identity-uid"},
		ExpectedIncarnationUid: "first", SetupScript: proto.String(""),
	}
}

func nestedExecutor(name, uid string, extra []byte) []byte {
	target := protowire.AppendString(protowire.AppendTag(nil, 1, protowire.BytesType), name)
	target = protowire.AppendString(protowire.AppendTag(target, 2, protowire.BytesType), uid)
	return protowire.AppendBytes(protowire.AppendTag(nil, 1, protowire.BytesType), append(target, extra...))
}

func placementWire(t *testing.T, c *sessionconfig.Configuration) []byte {
	t.Helper()
	wire, err := proto.MarshalOptions{Deterministic: true}.Marshal(c)
	if err != nil {
		t.Fatal(err)
	}
	return wire
}

func migratedDB(t *testing.T) *sql.DB {
	t.Helper()
	db := postgres.Open(t, integrationDatabase.Clone(t))
	if err := Up(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	return db
}

func insertSession(t *testing.T, db *sql.DB, session string) {
	t.Helper()
	var conversation string
	if err := db.QueryRowContext(t.Context(), `WITH c AS (
		INSERT INTO sampler_conversation(id,api) VALUES(gen_random_uuid(),'responses') RETURNING id
	) INSERT INTO sampler_session(id,conversation_id,account_uid,configuration,model,effort,source_id,cursor)
	SELECT $1,id,'owner','','model','medium','source',5 FROM c RETURNING conversation_id`, session).Scan(&conversation); err != nil {
		t.Fatal(err)
	}
}

func selectExecutor(t *testing.T, db *sql.DB, c *sessionconfig.Configuration) {
	t.Helper()
	target := c.Executor.Target
	postgres.Exec(t, db, `INSERT INTO sampler_executor_selection
		VALUES ($1,'source',$2,$3,$4,$5,$6)`, c.SessionId, c.ExecutionIdentity.Name,
		c.ExecutionIdentity.Uid, target.Uid, target.Name, target.Namespace)
}

func runBatch[C any](t *testing.T, db *sql.DB, batch func(context.Context, *sql.Tx) (background.Step[C], error)) background.Step[C] {
	t.Helper()
	step, err := postgresBatch(t.Context(), db, batch)
	if err != nil {
		t.Fatal(err)
	}
	return step
}

// postgresBatch commits one batch with a short lock timeout, as the Runner sets one.
func postgresBatch[C any](ctx context.Context, db *sql.DB, batch func(context.Context, *sql.Tx) (background.Step[C], error)) (background.Step[C], error) {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return background.Step[C]{}, err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `SET LOCAL lock_timeout = '100ms'`); err != nil {
		return background.Step[C]{}, err
	}
	step, err := batch(ctx, tx)
	if err != nil {
		return step, err
	}
	return step, tx.Commit()
}

func oldExecutor(id string) *sessionconfig.Configuration {
	c := placementConfiguration(id)
	c.Spec.Placement = sessionplacement.ForHarness(sessionpb.Harness_HARNESS_CENTRAL_SAMPLER, executorUID)
	c.Executor.Target.Namespace = "legacy"
	c.Executor.Owner = &identitypb.ServiceAccount{Namespace: "legacy", Name: c.Executor.Target.Name}
	return c
}

func executorPin(t *testing.T, c *sessionconfig.Configuration) []byte {
	t.Helper()
	data, err := proto.MarshalOptions{Deterministic: true}.Marshal(&ingresspb.SamplerJournalBinding{
		SessionId: c.SessionId, SourceId: "source", ExecutionIdentity: c.ExecutionIdentity, Executor: c.Executor.Target,
	})
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func insertExecutorPin(t *testing.T, db *sql.DB, id string, data []byte) {
	t.Helper()
	postgres.Exec(t, db, `INSERT INTO sampler_journal_protection
		(session_id,destination,store_id,verified_through,reclaimed_through,writer_service_uri,binding)
		VALUES ($1,'history','11111111-1111-4111-8111-111111111112',4,2,$2,$3)`, id, peertls.CentralSamplerURI, data)
}

func TestExecutorUIDsRevisitBusySessionsAndPins(t *testing.T) {
	db := migratedDB(t)
	ctx := t.Context()
	for _, id := range []string{"a", "b", "c", "d"} {
		insertSession(t, db, id)
		c := oldExecutor(id)
		if id == "d" {
			c.Executor.Owner, c.Executor.Target.Namespace = nil, "" // named, never pinned
		} else {
			insertExecutorPin(t, db, id, executorPin(t, c))
		}
		postgres.Exec(t, db, "UPDATE sampler_session SET configuration=$2 WHERE id=$1", id, placementWire(t, c))
		selectExecutor(t, db, c)
	}
	postgres.Exec(t, db, `UPDATE sampler_conversation SET owner=gen_random_uuid(),lease_until=now()+interval '1 hour'
		WHERE id=(SELECT conversation_id FROM sampler_session WHERE id='a')`)
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	b := oldExecutor("b")
	b.ExpectedIncarnationUid = "replacement"
	if _, err := tx.ExecContext(ctx, "UPDATE sampler_session SET configuration=$1 WHERE id='b'", placementWire(t, b)); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.ExecContext(ctx, "SELECT 1 FROM sampler_journal_protection WHERE session_id='c' FOR UPDATE"); err != nil {
		t.Fatal(err)
	}
	pass := func() background.Step[string] {
		t.Helper()
		return runBatch(t, db, func(ctx context.Context, tx *sql.Tx) (background.Step[string], error) {
			return executorUIDs(4)(ctx, tx, nil)
		})
	}
	if step := pass(); step.Next == nil || *step.Next != "d" || step.Rows != 1 || step.Skipped != 3 {
		t.Fatalf("expected only the idle unpinned Session to change: %+v", step)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	postgres.Exec(t, db, "UPDATE sampler_conversation SET owner=NULL,lease_until=NULL")
	if step := pass(); step.Rows != 3 || step.Skipped != 0 {
		t.Fatalf("expected three revisited Sessions: %+v", step)
	}
	if step := pass(); step.Rows != 0 || step.Skipped != 0 {
		t.Fatalf("repeat was not a no-op: %+v", step)
	}
	for _, id := range []string{"a", "b", "c", "d"} {
		c := oldExecutor(id)
		if id == "b" {
			c = b
		}
		c.Executor = &identitypb.SandboxDestination{Target: &identitypb.EnvironmentTarget{Uid: executorUID}}
		if postgres.Count(t, db, "SELECT count(*) FROM sampler_session WHERE id=$1 AND configuration=$2", id, placementWire(t, c)) != 1 {
			t.Fatalf("unexpected configuration after migration for %s", id)
		}
		if id != "d" && postgres.Count(t, db, `SELECT count(*) FROM sampler_journal_protection
			WHERE session_id=$1 AND binding=$2 AND destination='history' AND writer_service_uri=$3
			AND store_id='11111111-1111-4111-8111-111111111112' AND verified_through=4 AND reclaimed_through=2`,
			id, executorPin(t, c), peertls.CentralSamplerURI) != 1 {
			t.Fatalf("unexpected History pin or cursor for %s", id)
		}
	}
	if postgres.Count(t, db, "SELECT count(*) FROM sampler_journal_protection") != 3 {
		t.Fatal("migration invented a pin")
	}
}

func TestExecutorUIDsBusyCurrentRowsDoNotForceAnotherPass(t *testing.T) {
	db := migratedDB(t)
	for _, id := range []string{"a", "b", "c", "d"} {
		insertSession(t, db, id)
		c := oldExecutor(id)
		if id != "d" {
			c.Executor = &identitypb.SandboxDestination{Target: &identitypb.EnvironmentTarget{Uid: executorUID}}
		}
		postgres.Exec(t, db, "UPDATE sampler_session SET configuration=$2 WHERE id=$1", id, placementWire(t, c))
		selectExecutor(t, db, oldExecutor(id))
		insertExecutorPin(t, db, id, executorPin(t, c))
	}
	busy, err := db.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer busy.Rollback()
	for _, query := range []string{
		"SELECT id FROM sampler_session WHERE id='a' FOR UPDATE",
		"SELECT id FROM sampler_conversation WHERE id=(SELECT conversation_id FROM sampler_session WHERE id='b') FOR UPDATE",
		"SELECT session_id FROM sampler_journal_protection WHERE session_id='c' FOR UPDATE",
	} {
		if _, err := busy.ExecContext(t.Context(), query); err != nil {
			t.Fatal(err)
		}
	}
	for i, want := range []int64{1, 0} {
		last := []string{"d", "c"}[i]
		step := runBatch(t, db, func(ctx context.Context, tx *sql.Tx) (background.Step[string], error) {
			return executorUIDs(4)(ctx, tx, nil)
		})
		if step.Next == nil || *step.Next != last || step.Rows != want || step.Skipped != 0 {
			t.Fatalf("expected %d updates and no skips through %s: %+v", want, last, step)
		}
	}

	// A current configuration still has to match its pin, even on a busy Session.
	postgres.Exec(t, db, "UPDATE sampler_journal_protection SET binding=$1 WHERE session_id='a'", executorPin(t, oldExecutor("a")))
	if _, err := postgresBatch(t.Context(), db, func(ctx context.Context, tx *sql.Tx) (background.Step[string], error) {
		return executorUIDs(4)(ctx, tx, nil)
	}); err == nil {
		t.Fatal("ignored a mismatched pin on a busy UID-only Session")
	}
}

func TestExecutorUIDsRecheckCandidatesAfterScan(t *testing.T) {
	db := migratedDB(t)
	c := oldExecutor("a")
	insertSession(t, db, c.SessionId)
	selectExecutor(t, db, c)
	postgres.Exec(t, db, "UPDATE sampler_session SET configuration=$1 WHERE id='a'", placementWire(t, c))
	step := runBatch(t, db, func(ctx context.Context, tx *sql.Tx) (background.Step[string], error) {
		step, ids, err := executorCandidates(ctx, tx, nil, 1)
		if err != nil || len(ids) != 1 {
			t.Fatalf("expected one candidate: %v, %v", ids, err)
		}
		// Other transactions rebind the incarnation and create the first
		// History pin between the page snapshot and the Session lock.
		c.ExpectedIncarnationUid = "replacement"
		postgres.Exec(t, db, "UPDATE sampler_session SET configuration=$1 WHERE id='a'", placementWire(t, c))
		insertExecutorPin(t, db, "a", executorPin(t, c))
		return migrateExecutorCandidates(ctx, tx, step, ids)
	})
	c.Executor = &identitypb.SandboxDestination{Target: &identitypb.EnvironmentTarget{Uid: executorUID}}
	if step.Rows != 1 || step.Skipped != 0 || postgres.Count(t, db, `SELECT count(*)
		FROM sampler_session s JOIN sampler_journal_protection p ON p.session_id=s.id
		WHERE s.id='a' AND s.configuration=$1 AND p.binding=$2`, placementWire(t, c), executorPin(t, c)) != 1 {
		t.Fatalf("lost replacement incarnation or first pin: %+v", step)
	}
}

func TestExecutorUIDsResumeAfterLargeConfiguration(t *testing.T) {
	db := migratedDB(t)
	for _, id := range []string{"a", "b"} {
		insertSession(t, db, id)
		c := oldExecutor(id)
		if id == "a" {
			c.Spec.Instructions = strings.Repeat("x", 2<<20)
		}
		postgres.Exec(t, db, "UPDATE sampler_session SET configuration=$2 WHERE id=$1", id, placementWire(t, c))
		selectExecutor(t, db, c)
	}
	page := func(after *string) background.Step[string] {
		t.Helper()
		return runBatch(t, db, func(ctx context.Context, tx *sql.Tx) (background.Step[string], error) {
			return executorUIDs(2)(ctx, tx, after)
		})
	}
	first := page(nil)
	if first.Next == nil || *first.Next != "a" || first.Rows != 1 {
		t.Fatalf("expected page to stop after the large configuration: %+v", first)
	}
	if next := page(first.Next); next.Next == nil || *next.Next != "b" || next.Rows != 1 || page(next.Next).Next != nil {
		t.Fatalf("unprocessed suffix lost: %+v", next)
	}
}

func TestExecutorUIDsRejectAmbiguousInput(t *testing.T) {
	c := oldExecutor("a")
	pin := executorPin(t, c)
	valid := placementWire(t, c)
	for name, u := range map[string]executorChange{
		"unfinished placement": {id: "a", before: placementWire(t, placementConfiguration("a"))},
		"duplicate pin fields": {id: "a", before: valid, pin: append(pin, pin...)},
		"invalid pin":          {id: "a", before: valid, pin: []byte{0xff}},
	} {
		if err := u.prepare("source", peertls.CentralSamplerURI); err == nil {
			t.Errorf("accepted %s", name)
		}
	}
}

func TestExecutorUIDsRequireExactOriginalPin(t *testing.T) {
	db := migratedDB(t)
	ctx := t.Context()
	for _, id := range []string{"a", "b"} {
		insertSession(t, db, id)
		c := oldExecutor(id)
		postgres.Exec(t, db, "UPDATE sampler_session SET configuration=$2 WHERE id=$1", id, placementWire(t, c))
		selectExecutor(t, db, oldExecutor(id))
		insertExecutorPin(t, db, id, executorPin(t, c))
	}
	c := oldExecutor("b")
	pin := executorPin(t, c)
	finish := Background.RequireFinished(executorUIDsName, testOptions)
	for name, edit := range map[string]func(*ingresspb.SamplerJournalBinding){
		"session":          func(b *ingresspb.SamplerJournalBinding) { b.SessionId = "a" },
		"source":           func(b *ingresspb.SamplerJournalBinding) { b.SourceId = "other" },
		"identity":         func(b *ingresspb.SamplerJournalBinding) { b.ExecutionIdentity.Uid = "other" },
		"identity name":    func(b *ingresspb.SamplerJournalBinding) { b.ExecutionIdentity.Name = "other" },
		"executor":         func(b *ingresspb.SamplerJournalBinding) { b.Executor.Uid = "other" },
		"name":             func(b *ingresspb.SamplerJournalBinding) { b.Executor.Name = "other" },
		"namespace":        func(b *ingresspb.SamplerJournalBinding) { b.Executor.Namespace = "other" },
		"already stripped": func(b *ingresspb.SamplerJournalBinding) { b.Executor.Namespace, b.Executor.Name = "", "" },
		"unknown":          func(b *ingresspb.SamplerJournalBinding) { b.ProtoReflect().SetUnknown([]byte{0x28, 1}) },
	} {
		t.Run(name, func(t *testing.T) {
			var binding ingresspb.SamplerJournalBinding
			if err := proto.Unmarshal(pin, &binding); err != nil {
				t.Fatal(err)
			}
			edit(&binding)
			bad, err := proto.Marshal(&binding)
			if err != nil {
				t.Fatal(err)
			}
			postgres.Exec(t, db, "UPDATE sampler_journal_protection SET binding=$1 WHERE session_id='b'", bad)
			if err := finish(ctx, db); err == nil {
				t.Fatal("accepted a conflicting binding")
			}
			if postgres.Count(t, db, "SELECT count(*) FROM sampler_journal_protection WHERE session_id='b' AND binding=$1", bad) != 1 {
				t.Fatal("repaired a conflicting pin")
			}
		})
	}
	postgres.Exec(t, db, "UPDATE sampler_journal_protection SET binding=$1, writer_service_uri='other' WHERE session_id='b'", pin)
	if err := finish(ctx, db); err == nil {
		t.Fatal("accepted a conflicting writer")
	}
	if postgres.Count(t, db, `SELECT count(*) FROM central_sampler_background_migration
		WHERE name=$1 AND cursor IS NULL AND rows_done=0 AND last_error IS NOT NULL AND finished_at IS NULL`, executorUIDsName) != 1 ||
		postgres.Count(t, db, "SELECT count(*) FROM sampler_session WHERE id='a' AND configuration=$1", placementWire(t, oldExecutor("a"))) != 1 {
		t.Fatal("advanced past a conflicting pin")
	}
	postgres.Exec(t, db, "UPDATE sampler_journal_protection SET writer_service_uri=$1 WHERE session_id='b'", peertls.CentralSamplerURI)
	if err := finish(ctx, db); err != nil {
		t.Fatal(err)
	}
	if postgres.Count(t, db, "SELECT count(*) FROM central_sampler_background_migration WHERE name=$1 AND finished_at IS NOT NULL AND rows_done=2", executorUIDsName) != 1 {
		t.Fatal("incorrect completion after repair")
	}
}

func TestExecutorUIDsOnlyMigrateReviewedSessions(t *testing.T) {
	db := migratedDB(t)
	ctx := t.Context()
	for _, id := range []string{"a", "b", "c"} {
		insertSession(t, db, id)
		c := oldExecutor(id)
		postgres.Exec(t, db, "UPDATE sampler_session SET configuration=$2 WHERE id=$1", id, placementWire(t, c))
		insertExecutorPin(t, db, id, executorPin(t, c))
	}
	unchanged := func(id string) {
		t.Helper()
		c := oldExecutor(id)
		if postgres.Count(t, db, `SELECT count(*) FROM sampler_session s
			JOIN sampler_journal_protection p ON p.session_id=s.id
			WHERE s.id=$1 AND s.configuration=$2 AND p.binding=$3`,
			id, placementWire(t, c), executorPin(t, c)) != 1 {
			t.Fatalf("unexpected executor or pin change for %s", id)
		}
	}
	if postgres.Count(t, db, "SELECT count(*) FROM central_sampler_background_migration WHERE name=$1", executorUIDsName) != 0 {
		t.Fatal("enqueued before any selection")
	}
	step := runBatch(t, db, func(ctx context.Context, tx *sql.Tx) (background.Step[string], error) {
		return executorUIDs(4)(ctx, tx, nil)
	})
	if step.Next != nil || step.Skipped != 0 || step.Rows != 0 {
		t.Fatalf("empty selection: %+v", step)
	}
	finish := Background.RequireFinished(executorUIDsName, testOptions)
	selectExecutor(t, db, oldExecutor("c"))
	if err := finish(ctx, db); err != nil {
		t.Fatal(err)
	}
	unchanged("a")
	unchanged("b")
	// Later selections sort before the completed page. A stale second
	// selection must also roll back the first rewrite and both approvals.
	selectExecutor(t, db, oldExecutor("a"))
	stale := oldExecutor("b")
	stale.ExecutionIdentity.Uid = "other"
	selectExecutor(t, db, stale)
	if err := finish(ctx, db); err == nil {
		t.Fatal("accepted a stale execution identity")
	}
	unchanged("a")
	unchanged("b")
	if postgres.Count(t, db, "SELECT count(*) FROM sampler_executor_selection") != 2 {
		t.Fatal("consumed selection on rollback")
	}
	postgres.Exec(t, db, "DELETE FROM sampler_executor_selection WHERE session_id='b'")
	if err := finish(ctx, db); err != nil {
		t.Fatal(err)
	}
	unchanged("b")
	if postgres.Count(t, db, "SELECT count(*) FROM sampler_executor_selection") != 0 ||
		postgres.Count(t, db, "SELECT count(*) FROM central_sampler_background_migration WHERE name=$1 AND finished_at IS NOT NULL AND rows_done=2", executorUIDsName) != 1 {
		t.Fatal("expected exactly two completed rewrites")
	}
}
