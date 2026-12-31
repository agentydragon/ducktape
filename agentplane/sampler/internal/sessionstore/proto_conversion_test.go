package sessionstore

import (
	"context"
	"database/sql"
	"maps"
	"reflect"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/postgres/background"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/sqlcdb"
	"github.com/agentydragon/ducktape/agentplane/sampler/migrations"
	"github.com/agentydragon/ducktape/agentplane/testing/postgres"
	"github.com/google/uuid"
	"google.golang.org/protobuf/proto"
)

// storedRead is what the Sampler reads from a settled intent: its kind and call, recovery's outcome and, for a
// provider attempt, the request a retry resends and the failure it reports.
type storedRead struct {
	kind          IntentKind
	callID        string
	outcome       intentOutcome
	request       IntentPayload
	failureReason string
}

func readStoredIntent(t *testing.T, store *Store, id string) storedRead {
	t.Helper()
	var read storedRead
	err := store.transaction(t.Context(), "test.read_stored_intent", func(ctx context.Context, tx *sql.Tx) error {
		intent, err := intentFor(ctx, tx, id)
		if err != nil {
			return err
		}
		outcome, err := intent.outcome()
		if err != nil {
			return err
		}
		read.kind, read.callID, read.outcome = intent.Kind, intent.CallID, *outcome
		if intent.Kind != IntentSampling && intent.Kind != IntentCompaction {
			return nil
		}
		// A failure class makes the attempt reader report the failure, as the recovery frontier and a due retry do.
		row := sqlcdb.CurrentProviderAttemptRow{IntentID: id, FailureClass: string(ProviderAttemptTransient)}
		if err := tx.QueryRowContext(ctx, `SELECT a.step_id, COALESCE(a.recipe_id::text, ''), i.effect_kind, i.request_json,
			i.result_json, i.result_proto FROM sampler_provider_attempt a JOIN sampler_intent i ON i.id = a.intent_id WHERE i.id = $1`,
			id).Scan(&row.StepID, &row.RecipeID, &row.Kind, &row.Request, &row.ResultJson, &row.ResultProto); err != nil {
			return err
		}
		attempt, request, err := providerAttemptResult(ctx, sqlcdb.New(tx), row, nil)
		if err != nil {
			return err
		}
		read.request, read.failureReason = request, attempt.FailureReason
		return nil
	})
	if err != nil {
		t.Fatalf("read intent %s: %v", id, err)
	}
	return read
}

func sameStoredRead(left, right storedRead) bool {
	if left.kind != right.kind || left.callID != right.callID || !reflect.DeepEqual(left.outcome, right.outcome) ||
		left.failureReason != right.failureReason || left.request.Kind != right.request.Kind ||
		(left.request.ProviderRequest == nil) != (right.request.ProviderRequest == nil) {
		return false
	}
	if left.request.ProviderRequest == nil {
		return true
	}
	l, r := *left.request.ProviderRequest, *right.request.ProviderRequest
	if !maps.Equal(l.ProtocolHeaders, r.ProtocolHeaders) || !maps.Equal(l.RouteHeaders, r.RouteHeaders) ||
		!proto.Equal(l.CompactionSettings, r.CompactionSettings) || (l.RetryCondition == nil) != (r.RetryCondition == nil) {
		return false
	}
	if lc, rc := l.RetryCondition, r.RetryCondition; lc != nil && (lc.ContextID != rc.ContextID ||
		!reflect.DeepEqual(lc.PendingEffort, rc.PendingEffort) || !proto.Equal(lc.ExecutionSnapshot, rc.ExecutionSnapshot)) {
		return false
	}
	l.ProtocolHeaders, l.RouteHeaders, l.CompactionSettings, l.RetryCondition = nil, nil, nil, nil
	r.ProtocolHeaders, r.RouteHeaders, r.CompactionSettings, r.RetryCondition = nil, nil, nil, nil
	return reflect.DeepEqual(l, r)
}

// Converting the JSON that releases before Dec 31, 2026 stored in intents and recipes leaves what the Sampler
// reads from them unchanged.
func TestProtoConversionsKeepWhatTheSamplerReads(t *testing.T) {
	store := newTestStore(t)
	db := store.db
	conversation := uuid.NewString()
	postgres.Exec(t, db, `INSERT INTO sampler_conversation(id,api) VALUES ($1,'responses')`, conversation)
	postgres.Exec(t, db, `INSERT INTO sampler_content(id,kind,payload) VALUES ('fixture-profile','profile',''), ('fixture-items','items','')`)
	postgres.Exec(t, db, `INSERT INTO sampler_context(id,api,content_id,item_count) VALUES ('fixture-context','responses','fixture-items',1)`)

	call := `{"encoding":"json","call_id":"fixture-call","name":"exec","input":"{}","source_record":2}`
	stopped := `"partial_effects_possible":true,"provider_cancelled":false,"provider_completion_unknown":false,` +
		`"cells":{"fixture-cell:1":{"stopped":true}},"processes":{"7-fixture":{"exit_observed":false,"effects_unknown":true,"error":"fixture"}}`
	var ids []string
	for _, intent := range []struct{ kind, request, result string }{
		{"cell", `{"kind":"cell","call":` + call + `}`, `{"status":"rejected","dispatched":false,"reason":"pending code cell has no live host",` +
			`"call":` + call + `,"not_dispatched":[{"call_id":"fixture-call","output":[{"type":"input_text","text":"fixture"}]}]}`},
		{"cell", `{"kind":"cell","call":` + call + `}`, `{"status":"effects_unknown",` + stopped + `,"cleanup_complete":false}`},
		{"cell", `{"kind":"cell","call":` + call + `}`, `{"status":"interrupted","partial_effects_possible":true}`},
		{"cell", `{"kind":"cell","call":` + call + `}`, `{"call_id":"fixture-call","output":[]}`},
		{"cell", `{"kind":"cell","call":` + call + `}`, `{"status":"abandoned","automatic_replay":false,"remote_outcome":"OUTCOME_UNKNOWN"}`},
		{"interrupt", `{"kind":"interrupt","requests":["fixture-interrupt"]}`, `{"status":"interrupted",` + stopped + `,"cleanup_complete":true}`},
	} {
		id := uuid.NewString()
		postgres.Exec(t, db, `INSERT INTO sampler_intent(id,conversation_id,generation,effect_kind,request_json,result_json)
			VALUES ($1,$2,0,$3,$4::json,$5::json)`, id, conversation, intent.kind, intent.request, intent.result)
		ids = append(ids, id)
	}
	for _, attempt := range []struct {
		kind, api, recipe, result string
		context                   *string
	}{
		{
			"sampling", "responses", `"source_native_context_id":"fixture-context","context_id":"fixture-context",` +
				`"extra_headers":{"x-fixture":"route"},"source_control":{"pending_effort":"high","execution_snapshot":{` +
				`"cells":[{"cell_id":"fixture-cell","status":"live"}],"processes":[{"session_id":3,"status":"exited","tty":false,"exit_code":1}]}}`,
			`{"status":"abandoned","automatic_replay":false,"output_committed":false,"provider_completion_unknown":true,` +
				`"failure_class":"transient","failure_reason":"fixture overload","capacity_retry_until":"2026-12-30T12:00:00Z"}`,
			new("fixture-context"),
		},
		{
			"sampling", "responses", `"source_native_context_id":"fixture-context","context_id":"fixture-context","source_control":{}`,
			`{"status":"abandoned","automatic_replay":false,"output_committed":false,"provider_completion_unknown":true,` +
				`"remote_outcome":"OUTCOME_UNKNOWN","provider_retry_suppressed":"host_loss","failure_reason":"fixture host lost"}`,
			new("fixture-context"),
		},
		{
			"sampling", "responses", `"source_control":{"pending_effort":null,"execution_snapshot":null}`,
			`{"status":"interrupted",` + stopped + `,"cleanup_complete":true}`, nil,
		},
		{
			"compaction", "chat_completions", `"compaction_control":{"keep_recent_turns":0,"keep_recent_tokens":32,` +
				`"chat_user_messages_only":true,"per_message_effort":false,"replacement_role":"user","replacement_template":"Handoff: {{.Summary}}"}`,
			`{"status":"rejected","reason":"invalid native conversation continuation","error":"fixture","not_dispatched":[]}`, nil,
		},
	} {
		id := uuid.NewString()
		recipe := `{"kind":"` + attempt.kind + `","method":"POST","api":"` + attempt.api + `","connection":"fixture-connection",` +
			`"provider_model":"fixture-model","url":"https://provider.invalid/v1","headers":{"content-type":"application/json"},` +
			`"profile_id":"fixture-profile","projection_key":"",` + attempt.recipe + `}`
		postgres.Exec(t, db, `SELECT sampler_begin_provider_attempt($1, $2, 0, $3, $4::json, $1, 1::smallint, 1::smallint, 60, NULL, NULL,
			$5, 'fixture-profile', NULL, '', '{}', '{}', $6, 'fixture-connection', 'fixture-model', 'https://provider.invalid/v1')`,
			id, conversation, attempt.kind, recipe, attempt.context, attempt.api)
		postgres.Exec(t, db, `UPDATE sampler_intent SET result_json = $2::json WHERE id = $1`, id, attempt.result)
		ids = append(ids, id)
	}

	before := map[string]storedRead{}
	for _, id := range ids {
		before[id] = readStoredIntent(t, store, id)
	}
	options := background.Options{Lease: time.Minute, LockTimeout: time.Second, Poll: time.Second, MaxRetainedWAL: 1 << 40}
	for _, name := range []string{"recipe_protos", "intent_protos"} {
		if err := migrations.Background.RequireFinished(name, options)(t.Context(), db); err != nil {
			t.Fatal(err)
		}
	}
	if postgres.Count(t, db, `SELECT (SELECT count(*) FROM sampler_intent WHERE request_json IS NOT NULL OR result_json IS NOT NULL)
		+ (SELECT count(*) FROM sampler_request_recipe WHERE request_json IS NOT NULL)`) != 0 {
		t.Fatal("the conversions left JSON behind")
	}
	for _, id := range ids {
		if after := readStoredIntent(t, store, id); !sameStoredRead(before[id], after) {
			t.Errorf("intent %s reads %+v converted, %+v as JSON", id, after, before[id])
		}
	}
}
