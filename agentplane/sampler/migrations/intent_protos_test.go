package migrations

import (
	"database/sql"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/env/api/executorpb"
	"github.com/agentydragon/ducktape/agentplane/postgres/background"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/conversationstate"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/executorintent"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/intentrecord"
	"github.com/agentydragon/ducktape/agentplane/testing/postgres"
	"github.com/google/uuid"
	"github.com/lib/pq"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"
)

var testBackgroundOptions = background.Options{
	Lease: time.Minute, LockTimeout: time.Second, Poll: time.Second, MaxRetainedWAL: 1 << 40,
}

// Pages of two keys, cut after the first key past 64 stored bytes, cross between rows of every shape.
var pagedProtoConversions = background.Set{
	Table: Background.Table,
	Migrations: []background.Migration{
		background.New("recipe_protos", recipeProtos(2)),
		background.New("intent_protos", intentProtos(2, 64)),
		background.New("interrupt_protos", interruptProtos(2, 64)),
	},
}

const testConversation = "00000000-0000-4000-8000-00000000c000"

// legacyFixture is a database at Goose 94 with one conversation, a profile and a native context.
func legacyFixture(t *testing.T) *sql.DB {
	t.Helper()
	db := postgres.Open(t, integrationDatabase.Clone(t))
	provider, err := schema.Provider(db)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := provider.UpTo(t.Context(), 94); err != nil {
		t.Fatal(err)
	}
	postgres.Exec(t, db, `INSERT INTO sampler_conversation(id,api) VALUES ($1,'responses')`, testConversation)
	postgres.Exec(t, db, `INSERT INTO sampler_content(id,kind,payload) VALUES ('fixture-profile','profile',''), ('fixture-items','items','')`)
	postgres.Exec(t, db, `INSERT INTO sampler_context(id,api,content_id,item_count) VALUES ('fixture-context','responses','fixture-items',1)`)
	return db
}

// enqueueProtoConversions applies the schema up to the steps that require the conversions finished.
func enqueueProtoConversions(t *testing.T, db *sql.DB) {
	t.Helper()
	provider, err := schema.Provider(db)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := provider.UpTo(t.Context(), 97); err != nil {
		t.Fatal(err)
	}
}

// convertProtos enqueues the conversions, finishes them in small pages, then applies the rest of the schema.
func convertProtos(t *testing.T, db *sql.DB) {
	t.Helper()
	enqueueProtoConversions(t, db)
	for _, migration := range pagedProtoConversions.Migrations {
		if err := pagedProtoConversions.RequireFinished(migration.Name, testBackgroundOptions)(t.Context(), db); err != nil {
			t.Fatal(err)
		}
	}
	if err := Up(t.Context(), db); err != nil {
		t.Fatal(err)
	}
}

// beginJSONAttempt records a provider attempt as the release before recipe protos did, with recipe as its JSON.
func beginJSONAttempt(t *testing.T, db *sql.DB, intent, kind, api, recipe string, context *string) {
	t.Helper()
	postgres.Exec(t, db, `SELECT sampler_begin_provider_attempt($1, $2, 0, $3, $4::json, $1, 1::smallint, 1::smallint, 60, NULL, NULL,
		$5, 'fixture-profile', NULL, '', '{}', '{}', $6, 'fixture-connection', 'fixture-model', 'https://provider.invalid/v1')`,
		intent, testConversation, kind, recipe, context, api)
}

func expectProto(t *testing.T, what string, wire []byte, message, want proto.Message) {
	t.Helper()
	if want == nil {
		if wire != nil {
			t.Errorf("%s: stored %x, want NULL", what, wire)
		}
		return
	}
	if wire == nil {
		t.Errorf("%s: NULL, want %v", what, want)
		return
	}
	if err := proto.Unmarshal(wire, message); err != nil || !proto.Equal(message, want) {
		t.Errorf("%s: converted %v (%v), want %v", what, message, err, want)
	}
}

func TestRecipeProtosConvertJSON(t *testing.T) {
	db := legacyFixture(t)
	const retried, fresh, compaction, unsetRole = "00000000-0000-4000-8000-0000000000a1", "00000000-0000-4000-8000-0000000000a2",
		"00000000-0000-4000-8000-0000000000a3", "00000000-0000-4000-8000-0000000000a5"
	beginJSONAttempt(t, db, retried, "sampling", "responses", `{"kind":"sampling","method":"POST","api":"responses",
		"connection":"fixture-connection","provider_model":"fixture-model","url":"https://provider.invalid/v1",
		"headers":{"content-type":"application/json"},"extra_headers":{"x-fixture":"route"},"context_id":"fixture-context",
		"profile_id":"fixture-profile","projection_key":"","source_native_context_id":"fixture-context",
		"source_control":{"pending_effort":"high","execution_snapshot":{"cells":[{"cell_id":"fixture-cell","status":"live"}],
		"processes":[{"session_id":3,"status":"running","tty":true,"exit_code":null}]}}}`, new("fixture-context"))
	// A request rendered from no native context was never retried.
	beginJSONAttempt(t, db, fresh, "sampling", "responses", `{"kind":"sampling","method":"POST","api":"responses",
		"connection":"fixture-connection","provider_model":"fixture-model","url":"https://provider.invalid/v1",
		"headers":{"content-type":"application/json"},"profile_id":"fixture-profile","projection_key":"",
		"source_control":{"pending_effort":null,"execution_snapshot":null}}`, nil)
	beginJSONAttempt(t, db, compaction, "compaction", "chat_completions", `{"kind":"compaction","method":"POST",
		"api":"chat_completions","connection":"fixture-connection","provider_model":"fixture-model",
		"url":"https://provider.invalid/v1","headers":{"content-type":"application/json"},"profile_id":"fixture-profile",
		"projection_key":"","compaction_control":{"keep_recent_tokens":2000,"chat_user_messages_only":true,
		"replacement_role":"user","replacement_template":"Summary: {summary}"}}`, nil)
	// A route without a replacement message_role wrote no replacement_role.
	beginJSONAttempt(t, db, unsetRole, "compaction", "chat_completions", `{"kind":"compaction","method":"POST",
		"api":"chat_completions","connection":"fixture-connection","provider_model":"fixture-model",
		"url":"https://provider.invalid/v1","headers":{"content-type":"application/json"},"profile_id":"fixture-profile",
		"projection_key":"","compaction_control":{"keep_recent_turns":0,"keep_recent_tokens":2000,"chat_user_messages_only":true,
		"per_message_effort":false,"replacement_template":"Summary: {summary}"}}`, nil)
	convertProtos(t, db)

	read := func(id string) (request []byte, retryContext, retryEffort sql.NullString) {
		if err := db.QueryRowContext(t.Context(), `SELECT request_proto, retry_context_id, retry_pending_effort
			FROM sampler_request_recipe WHERE recipe_id = $1 AND request_json IS NULL`, id).Scan(&request, &retryContext, &retryEffort); err != nil {
			t.Fatal(err)
		}
		return request, retryContext, retryEffort
	}
	request, retryContext, retryEffort := read(retried)
	expectProto(t, "retried recipe", request, &intentrecord.ProviderRequest{}, &intentrecord.ProviderRequest{
		ProtocolHeaders: map[string]string{"content-type": "application/json"}, RouteHeaders: map[string]string{"x-fixture": "route"},
		RetryExecutionSnapshot: &conversationstate.ExecutionSnapshot{
			Cells:     []*conversationstate.ExecutionSnapshot_Cell{{CellId: "fixture-cell", Status: "live"}},
			Processes: []*conversationstate.ExecutionSnapshot_Process{{SessionId: 3, Status: "running", Tty: true}},
		},
	})
	if retryContext.String != "fixture-context" || retryEffort.String != "high" {
		t.Errorf("retried recipe requires context %v and effort %v", retryContext, retryEffort)
	}
	request, retryContext, retryEffort = read(fresh)
	expectProto(t, "fresh recipe", request, &intentrecord.ProviderRequest{}, &intentrecord.ProviderRequest{
		ProtocolHeaders: map[string]string{"content-type": "application/json"},
	})
	if retryContext.Valid || retryEffort.Valid {
		t.Errorf("fresh recipe requires context %v and effort %v", retryContext, retryEffort)
	}
	request, _, _ = read(compaction)
	expectProto(t, "compaction recipe", request, &intentrecord.ProviderRequest{}, &intentrecord.ProviderRequest{
		ProtocolHeaders: map[string]string{"content-type": "application/json"},
		CompactionSettings: &intentrecord.CompactionSettings{Api: &intentrecord.CompactionSettings_ChatCompletions{
			ChatCompletions: &intentrecord.ChatCompactionSettings{
				KeepRecentTokens: 2000, ReplacementRole: intentrecord.ChatRole_CHAT_ROLE_USER, ReplacementTemplate: "Summary: {summary}",
			},
		}},
	})
	request, _, _ = read(unsetRole)
	expectProto(t, "compaction recipe without a replacement role", request, &intentrecord.ProviderRequest{}, &intentrecord.ProviderRequest{
		ProtocolHeaders: map[string]string{"content-type": "application/json"},
		CompactionSettings: &intentrecord.CompactionSettings{Api: &intentrecord.CompactionSettings_ChatCompletions{
			ChatCompletions: &intentrecord.ChatCompactionSettings{KeepRecentTokens: 2000, ReplacementTemplate: "Summary: {summary}"},
		}},
	})
}

func TestRecipeProtosRefuseJSONThatDisagreesWithColumns(t *testing.T) {
	db := legacyFixture(t)
	beginJSONAttempt(t, db, "00000000-0000-4000-8000-0000000000a4", "sampling", "responses", `{"kind":"sampling","method":"POST",
		"api":"responses","connection":"fixture-connection","provider_model":"other-model","url":"https://provider.invalid/v1",
		"headers":{},"profile_id":"fixture-profile","projection_key":""}`, nil)
	enqueueProtoConversions(t, db)
	if err := pagedProtoConversions.RequireFinished("recipe_protos", testBackgroundOptions)(t.Context(), db); err == nil {
		t.Fatal("converted a recipe whose JSON names another model than its column")
	}
}

// Intent shapes from staging samples of Dec 30 and 31, 2026, with fixture values.
var (
	unknown    = executorintent.Outcome_OUTCOME_UNKNOWN
	stoppedRun = `"cells":{"fixture-cell:1":{"stopped":true},"fixture-cell:2":{"error":"fixture stop error"}},` +
		`"processes":{"7-fixture":{"exit_observed":false,"effects_unknown":true,"error":"fixture terminate error"},` +
		`"8-fixture":{"exit_observed":true,"result":{"output":"bye","exit_code":0}}}`
	stoppedTurn = &intentrecord.InterruptResult{
		Cells: map[string]*intentrecord.CellStop{
			"fixture-cell:1": {Outcome: &intentrecord.CellStop_Stopped{Stopped: true}},
			"fixture-cell:2": {Outcome: &intentrecord.CellStop_Error{Error: "fixture stop error"}},
		},
		Processes: map[string]*intentrecord.ProcessStop{
			"7-fixture": {Outcome: &intentrecord.ProcessStop_Error{Error: "fixture terminate error"}},
			"8-fixture": {Outcome: &intentrecord.ProcessStop_Exited{Exited: &intentrecord.ExitedProcess{Output: "bye", ExitCode: new(int32(0))}}},
		},
	}
)

type legacyIntent struct {
	name, kind      string
	request, result *string
	wantRequest     proto.Message
	wantResult      proto.Message
	newRequest      func() proto.Message
	newResult       func() proto.Message
}

func executorIntent(name, request, result string, wantRequest *executorintent.Request, wantResult *executorintent.Result) legacyIntent {
	return legacyIntent{
		name: name, kind: "executor", request: &request, result: &result, wantRequest: wantRequest, wantResult: wantResult,
		newRequest: func() proto.Message { return &executorintent.Request{} }, newResult: func() proto.Message { return &executorintent.Result{} },
	}
}

func TestIntentProtosConvertJSON(t *testing.T) {
	db := legacyFixture(t)
	toolRequest := `{"kind":"tool","cell_id":"fixture-cell:1","runtime_tool_call_id":"fixture-tool-call",` +
		`"tool_name":{"name":"exec_command","namespace":null},"tool_kind":"function","input":{"cmd":"true"}}`
	wantToolRequest := &intentrecord.ToolRequest{
		CellId: "fixture-cell:1", RuntimeToolCallId: "fixture-tool-call", ToolName: "exec_command", ToolKind: "function",
		Input: []byte(`{"cmd":"true"}`),
	}
	tool := func(name, result string, want *intentrecord.ToolResult) legacyIntent {
		return legacyIntent{
			name: name, kind: "tool", request: &toolRequest, result: &result, wantRequest: wantToolRequest, wantResult: want,
			newRequest: func() proto.Message { return &intentrecord.ToolRequest{} }, newResult: func() proto.Message { return &intentrecord.ToolResult{} },
		}
	}
	cellRequest := `{"kind":"cell","call":{"encoding":"json","call_id":"fixture-call","name":"exec","input":"{}","source_record":4}}`
	wantCellRequest := &intentrecord.CellRequest{Call: &intentrecord.ToolCall{
		Encoding: "json", CallId: "fixture-call", Name: "exec", Input: "{}", SourceRecord: 4,
	}}
	cell := func(name, result string, want *intentrecord.CellResult) legacyIntent {
		return legacyIntent{
			name: name, kind: "cell", request: &cellRequest, result: &result, wantRequest: wantCellRequest, wantResult: want,
			newRequest: func() proto.Message { return &intentrecord.CellRequest{} }, newResult: func() proto.Message { return &intentrecord.CellResult{} },
		}
	}
	readRequest := `{"kind":"executor","method":"process/read","params":{"processId":"7-fixture","afterSeq":3}}`
	wantRead := &executorintent.Request{Operation: &executorintent.Request_ReadProcess{ReadProcess: &executorpb.ReadProcessRequest{}}}
	output := `[{"type":"input_text","text":"fixture output"}]`
	intents := []legacyIntent{
		executorIntent("initialize", `{"kind":"executor","method":"initialize","resume_session_id":null,"execution_scope":{"cwd":"/fixture"}}`,
			`{"outcome":"completed","request_id":"fixture","execution_session_id":"fixture-session","sessionId":"fixture-session","environmentInfo":{}}`,
			&executorintent.Request{Operation: &executorintent.Request_OpenSession{OpenSession: &executorpb.OpenSessionRequest{}}},
			&executorintent.Result{Outcome: executorintent.Outcome_OUTCOME_COMPLETED}),
		executorIntent("rebinding initialize", `{"kind":"executor","method":"initialize","resume_session_id":"fixture-session",`+
			`"execution_scope":{"cwd":"/fixture"},"incarnation_rebind_from":"fixture-previous-incarnation"}`,
			`{"outcome":"completed","request_id":"fixture","execution_session_id":"fixture-session","sessionId":"fixture-session","environmentInfo":{}}`,
			&executorintent.Request{Operation: &executorintent.Request_OpenSession{OpenSession: &executorpb.OpenSessionRequest{}}},
			&executorintent.Result{Outcome: executorintent.Outcome_OUTCOME_COMPLETED}),
		executorIntent("read", readRequest,
			`{"outcome":"completed","request_id":"fixture","execution_session_id":"fixture-session","chunks":[],"closed":false,"exitCode":null,"exited":false,"failure":null,"nextSeq":4}`,
			wantRead, &executorintent.Result{Outcome: executorintent.Outcome_OUTCOME_COMPLETED}),
		executorIntent("rejected", readRequest,
			`{"outcome":"rejected","request_id":"fixture","execution_session_id":"fixture-session","rejected":{"code":-32602,"message":"fixture"}}`,
			wantRead, &executorintent.Result{Outcome: executorintent.Outcome_OUTCOME_REJECTED}),
		executorIntent("not dispatched", readRequest, `{"outcome":"not_dispatched","request_id":"fixture","method":"process/read","reason":"fixture"}`,
			wantRead, &executorintent.Result{Outcome: executorintent.Outcome_OUTCOME_NOT_DISPATCHED}),
		executorIntent("accepted write", `{"kind":"executor","method":"process/write","params":{"processId":"7-fixture","chunk":"eA=="}}`,
			`{"execution_session_id":"fixture-session","outcome":"completed","request_id":"fixture","status":"accepted"}`,
			&executorintent.Request{Operation: &executorintent.Request_WriteProcess{WriteProcess: &executorpb.WriteProcessRequest{}}},
			&executorintent.Result{Outcome: executorintent.Outcome_OUTCOME_COMPLETED}),
		executorIntent("failure", readRequest, `{"status":"abandoned","automatic_replay":false,"environment_state":"missing",`+
			`"intent_id":"fixture","method":"process/read","remote_outcome":"not_dispatched","request_outcome":"not_dispatched","transport_error":"fixture"}`,
			wantRead, &executorintent.Result{Outcome: executorintent.Outcome_OUTCOME_NOT_DISPATCHED}),
		executorIntent("abandoned", readRequest, `{"status":"abandoned","remote_outcome":"OUTCOME_UNKNOWN","automatic_replay":false}`,
			wantRead, &executorintent.Result{Outcome: unknown, Detail: &executorintent.Result_Abandoned{Abandoned: &executorintent.Abandoned{}}}),
		executorIntent("interrupted", readRequest, `{"status":"interrupted","partial_effects_possible":true}`,
			wantRead, &executorintent.Result{Outcome: unknown, Detail: &executorintent.Result_Interrupted{Interrupted: &executorintent.Interrupted{}}}),
		{
			name: "unresolved", kind: "executor", request: new(`{"kind":"executor","method":"fs/close","params":{"handle":"fixture"}}`),
			wantRequest: &executorintent.Request{Operation: &executorintent.Request_CloseFile{CloseFile: &executorpb.CloseFileRequest{}}},
			newRequest:  func() proto.Message { return &executorintent.Request{} },
		},
		tool("exec output", `{"chunk_id":"fixture","exit_code":0,"original_token_count":1,"output":"ok","wall_time_seconds":0.5}`,
			&intentrecord.ToolResult{Outcome: &intentrecord.ToolResult_Output{
				Output: []byte(`{"chunk_id":"fixture","exit_code":0,"original_token_count":1,"output":"ok","wall_time_seconds":0.5}`),
			}}),
		tool("refusal", `{"error":"fixture refusal"}`, &intentrecord.ToolResult{Outcome: &intentrecord.ToolResult_Error{Error: "fixture refusal"}}),
		tool("execution failure", `{"automatic_replay":false,"error":"fixture failure","execution_session_id":"fixture-session",`+
			`"executor_intent_id":"fixture","process_id":"7-fixture","remote_outcome":"OUTCOME_UNKNOWN"}`,
			&intentrecord.ToolResult{Outcome: &intentrecord.ToolResult_ExecutionFailure{
				ExecutionFailure: &executorintent.ExecutionFailure{Message: "fixture failure"},
			}}),
		tool("viewed image", `{"detail":"auto","image_url":"sha256:fixture"}`, &intentrecord.ToolResult{Outcome: &intentrecord.ToolResult_ViewedImage{
			ViewedImage: &intentrecord.ViewedImage{ImageUrl: "sha256:fixture", Detail: "auto"},
		}}),
		tool("abandoned tool", `{"status":"abandoned","automatic_replay":false,"remote_outcome":"OUTCOME_UNKNOWN"}`,
			&intentrecord.ToolResult{Outcome: &intentrecord.ToolResult_Abandoned{Abandoned: &intentrecord.Abandoned{}}}),
		tool("failed operation", `{"status":"abandoned","automatic_replay":false,"execution_session_id":"fixture-session",`+
			`"method":"process/read","remote_outcome":"not_dispatched","request_outcome":"not_dispatched","transport_error":"fixture"}`,
			&intentrecord.ToolResult{Outcome: &intentrecord.ToolResult_ExecutionFailure{ExecutionFailure: &executorintent.ExecutionFailure{}}}),
		cell("cell output", `{"call_id":"fixture-call","output":`+output+`,"success":false,"dispatched":true,`+
			`"code_mode_host_response":{"status":"error","method":"session/execute","phase":"response","message":"fixture","execution_started":false}}`,
			&intentrecord.CellResult{Outcome: &intentrecord.CellResult_Output{Output: &intentrecord.CellOutput{
				Output: []byte(output), Success: new(false), Dispatched: new(true),
				HostError: &intentrecord.CodeModeHostError{Method: "session/execute", Phase: "response", Message: "fixture", ExecutionStarted: new(false)},
			}}}),
		cell("rejected cell", `{"status":"rejected","reason":"pending code cell has no live host","dispatched":false,`+
			`"call":{"encoding":"json","call_id":"fixture-call","name":"exec","input":"{}"},"not_dispatched":[{"call_id":"fixture-call","output":`+output+`}]}`,
			&intentrecord.CellResult{Outcome: &intentrecord.CellResult_Rejected{Rejected: &intentrecord.Rejection{
				Failure:       &intentrecord.Failure{Reason: "pending code cell has no live host", Dispatched: new(false)},
				NotDispatched: []*intentrecord.UndispatchedCall{{CallId: "fixture-call", Output: []byte(output)}},
			}}}),
		cell("interrupted cell", `{"status":"effects_unknown","partial_effects_possible":true,"provider_cancelled":false,`+
			`"provider_completion_unknown":false,`+stoppedRun+`,"cleanup_complete":false}`,
			&intentrecord.CellResult{Outcome: &intentrecord.CellResult_Interrupted{Interrupted: &intentrecord.Interrupted{Turn: stoppedTurn}}}),
		cell("cleaned up cell", `{"status":"interrupted","partial_effects_possible":true}`,
			&intentrecord.CellResult{Outcome: &intentrecord.CellResult_Interrupted{Interrupted: &intentrecord.Interrupted{}}}),
		{
			name: "process interrupt", kind: "interrupt_process", request: new(`{"kind":"interrupt_process","session_id":"8-fixture"}`),
			result:      new(`{"exit_observed":true,"result":{"output":"bye","exit_code":null}}`),
			wantRequest: &intentrecord.ProcessInterruptRequest{ProcessId: "8-fixture"},
			wantResult: &intentrecord.ProcessInterruptResult{Outcome: &intentrecord.ProcessInterruptResult_Exited{
				Exited: &intentrecord.ExitedProcess{Output: "bye"},
			}},
			newRequest: func() proto.Message { return &intentrecord.ProcessInterruptRequest{} },
			newResult:  func() proto.Message { return &intentrecord.ProcessInterruptResult{} },
		},
		{
			name: "turn interrupt", kind: "interrupt", request: new(`{"kind":"interrupt","requests":["fixture-interrupt"]}`),
			result: new(`{"status":"effects_unknown","provider_cancelled":true,"provider_completion_unknown":true,` + stoppedRun +
				`,"cleanup_complete":false,"cleanup_error":"fixture cleanup error"}`),
			wantRequest: &intentrecord.InterruptRequest{InterruptIds: []string{"fixture-interrupt"}},
			wantResult: &intentrecord.InterruptResult{
				ProviderCancelled: true, Cells: stoppedTurn.Cells, Processes: stoppedTurn.Processes, CleanupError: "fixture cleanup error",
			},
			newRequest: func() proto.Message { return &intentrecord.InterruptRequest{} },
			newResult:  func() proto.Message { return &intentrecord.InterruptResult{} },
		},
	}
	for i, intent := range intents {
		postgres.Exec(t, db, `INSERT INTO sampler_intent(id,conversation_id,generation,effect_kind,request_json,result_json)
			VALUES ($1,$2,0,$3,$4::json,$5::json)`, intentID(i), testConversation, intent.kind, intent.request, intent.result)
	}

	// Provider intents, by their recipe's API.
	recipe := func(kind, api string) string {
		return `{"kind":"` + kind + `","method":"POST","api":"` + api + `","connection":"fixture-connection","provider_model":"fixture-model",` +
			`"url":"https://provider.invalid/v1","headers":{},"profile_id":"fixture-profile","projection_key":""}`
	}
	deadline := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
	providers := []struct {
		name, kind, api, result string
		want                    *intentrecord.ProviderResult
	}{
		{
			"responses", "sampling", "responses", `{"response":{"id":"resp_fixture","usage":{"total_tokens":3}}}`,
			&intentrecord.ProviderResult{Outcome: &intentrecord.ProviderResult_Responses{Responses: &intentrecord.ResponsesResult{
				Response: []byte(`{"id":"resp_fixture","usage":{"total_tokens":3}}`),
			}}},
		},
		{
			"responses without a response", "compaction", "responses", `{"response":null}`,
			&intentrecord.ProviderResult{Outcome: &intentrecord.ProviderResult_Responses{Responses: &intentrecord.ResponsesResult{}}},
		},
		{
			"chat completions", "sampling", "chat_completions", `{"finish_reason":"stop","id":"chatcmpl-fixture","usage":null}`,
			&intentrecord.ProviderResult{Outcome: &intentrecord.ProviderResult_ChatCompletions{ChatCompletions: &intentrecord.ChatCompletionsResult{
				Id: "chatcmpl-fixture", FinishReason: "stop",
			}}},
		},
		{
			"anthropic", "sampling", "anthropic_messages",
			`{"context_tokens":12,"http_status":200,"provider_request_id":"req_fixture","response":{"id":"msg_fixture"}}`,
			&intentrecord.ProviderResult{Outcome: &intentrecord.ProviderResult_Anthropic{Anthropic: &intentrecord.AnthropicResult{
				ContextTokens: new(int32(12)), HttpStatus: 200, ProviderRequestId: "req_fixture", Response: []byte(`{"id":"msg_fixture"}`),
			}}},
		},
		{
			"anthropic compaction with its replacement context", "compaction", "anthropic_messages",
			`{"context_tokens":12,"http_status":200,"provider_request_id":"req_fixture",` +
				`"replacement":{"messages":[{"role":"user","content":"fixture summary"}]},"response":{"id":"msg_fixture"}}`,
			&intentrecord.ProviderResult{Outcome: &intentrecord.ProviderResult_Anthropic{Anthropic: &intentrecord.AnthropicResult{
				ContextTokens: new(int32(12)), HttpStatus: 200, ProviderRequestId: "req_fixture", Response: []byte(`{"id":"msg_fixture"}`),
			}}},
		},
		{
			"transient failure", "sampling", "responses", `{"status":"abandoned","automatic_replay":false,"output_committed":false,` +
				`"provider_completion_unknown":true,"failure_class":"transient","failure_reason":"fixture overload",` +
				`"capacity_retry_until":"2026-12-30T12:00:00Z"}`,
			&intentrecord.ProviderResult{Outcome: &intentrecord.ProviderResult_Abandoned{Abandoned: &intentrecord.ProviderAbandoned{
				FailureClass: intentrecord.ProviderFailureClass_PROVIDER_FAILURE_CLASS_TRANSIENT, FailureReason: "fixture overload",
				CapacityRetryUntil: timestamppb.New(deadline),
			}}},
		},
		{
			"host loss", "sampling", "responses", `{"status":"abandoned","automatic_replay":false,"output_committed":false,` +
				`"provider_completion_unknown":true,"remote_outcome":"OUTCOME_UNKNOWN","provider_retry_suppressed":"host_loss",` +
				`"failure_reason":"fixture host lost"}`,
			&intentrecord.ProviderResult{Outcome: &intentrecord.ProviderResult_Abandoned{Abandoned: &intentrecord.ProviderAbandoned{
				FailureReason: "fixture host lost", RetrySuppression: intentrecord.ProviderRetrySuppression_PROVIDER_RETRY_SUPPRESSION_HOST_LOSS,
			}}},
		},
		{
			"rejected", "sampling", "responses", `{"status":"rejected","reason":"invalid native conversation continuation",` +
				`"error":"fixture","response":{"id":"resp_fixture"},"not_dispatched":[]}`,
			&intentrecord.ProviderResult{Outcome: &intentrecord.ProviderResult_Rejected{Rejected: &intentrecord.Rejection{
				Failure: &intentrecord.Failure{Reason: "invalid native conversation continuation"},
			}}},
		},
		{
			"interrupted", "sampling", "responses", `{"status":"interrupted","partial_effects_possible":true,"provider_cancelled":true,` +
				`"provider_completion_unknown":true,"cells":{},"processes":{},"cleanup_complete":true}`,
			&intentrecord.ProviderResult{Outcome: &intentrecord.ProviderResult_Interrupted{Interrupted: &intentrecord.Interrupted{
				Turn: &intentrecord.InterruptResult{ProviderCancelled: true, CleanupComplete: true},
			}}},
		},
	}
	for i, provider := range providers {
		id := intentID(100 + i)
		beginJSONAttempt(t, db, id, provider.kind, provider.api, recipe(provider.kind, provider.api), nil)
		postgres.Exec(t, db, `UPDATE sampler_intent SET result_json = $2::json WHERE id = $1`, id, provider.result)
	}
	// A provider intent begun without a provider call recorded its own request.
	noCall := intentID(200)
	postgres.Exec(t, db, `SELECT sampler_begin_provider_attempt($1, $2, 0, 'compaction', '{"kind":"compaction"}'::json, $1, 1::smallint,
		1::smallint, 60, NULL, NULL, NULL, NULL, NULL, '', '{}', '{}', 'responses', 'fixture-connection', 'fixture-model', 'https://provider.invalid/v1')`,
		noCall, testConversation)
	postgres.Exec(t, db, `UPDATE sampler_intent SET result_json = '{"status":"rejected","reason":"fixture","dispatched":false}' WHERE id = $1`, noCall)

	convertProtos(t, db)

	read := func(id string) (request, result []byte) {
		if err := db.QueryRowContext(t.Context(), `SELECT request_proto, result_proto FROM sampler_intent
			WHERE id = $1 AND request_json IS NULL AND result_json IS NULL`, id).Scan(&request, &result); err != nil {
			t.Fatal(err)
		}
		return request, result
	}
	for i, intent := range intents {
		request, result := read(intentID(i))
		expectProto(t, intent.name+" request", request, intent.newRequest(), intent.wantRequest)
		if intent.wantResult == nil {
			expectProto(t, intent.name+" result", result, nil, nil)
			continue
		}
		expectProto(t, intent.name+" result", result, intent.newResult(), intent.wantResult)
	}
	for i, provider := range providers {
		request, result := read(intentID(100 + i))
		if request != nil {
			t.Errorf("%s: stored its own request %x beside its recipe", provider.name, request)
		}
		expectProto(t, provider.name, result, &intentrecord.ProviderResult{}, provider.want)
	}
	request, result := read(noCall)
	expectProto(t, "no provider call request", request, &intentrecord.NoProviderRequest{}, &intentrecord.NoProviderRequest{})
	expectProto(t, "no provider call result", result, &intentrecord.ProviderResult{}, &intentrecord.ProviderResult{
		Outcome: &intentrecord.ProviderResult_Rejected{Rejected: &intentrecord.Rejection{
			Failure: &intentrecord.Failure{Reason: "fixture", Dispatched: new(false)},
		}},
	})
	if n := postgres.Count(t, db, `SELECT count(*) FROM central_sampler_background_migration
		WHERE name = 'intent_protos' AND finished_at IS NOT NULL AND rows_done = $1`, len(intents)+len(providers)+1); n != 1 {
		t.Error("intent_protos did not finish having converted every JSON intent once")
	}
}

func TestInterruptProtosConvertJSON(t *testing.T) {
	db := legacyFixture(t)
	interrupts := []struct {
		name, result string
		want         *intentrecord.TurnInterruptResult
	}{
		{
			"applied", `{"status":"effects_unknown","partial_effects_possible":true,"provider_cancelled":false,` +
				`"provider_completion_unknown":false,` + stoppedRun + `,"cleanup_complete":false}`,
			&intentrecord.TurnInterruptResult{Outcome: &intentrecord.TurnInterruptResult_Applied{Applied: stoppedTurn}},
		},
		{
			"target turn ended", `{"status":"not_applied","reason":"target turn ended","turn_result":"compact"}`,
			&intentrecord.TurnInterruptResult{Outcome: &intentrecord.TurnInterruptResult_TargetTurnEnded{
				TargetTurnEnded: intentrecord.TurnResult_TURN_RESULT_COMPACT,
			}},
		},
		{
			"owner released", `{"status":"not_applied","reason":"owner completed before observing request"}`,
			&intentrecord.TurnInterruptResult{Outcome: &intentrecord.TurnInterruptResult_OwnerReleased{OwnerReleased: &intentrecord.OwnerReleased{}}},
		},
	}
	for i, interrupt := range interrupts {
		postgres.Exec(t, db, `INSERT INTO sampler_interrupt(id,conversation_id,generation,target_turn,result_json)
			VALUES ($1,$2,0,'fixture-turn',$3::json)`, intentID(i), testConversation, interrupt.result)
	}
	pending := intentID(len(interrupts))
	postgres.Exec(t, db, `INSERT INTO sampler_interrupt(id,conversation_id,generation,target_turn) VALUES ($1,$2,0,'fixture-turn')`,
		pending, testConversation)
	convertProtos(t, db)
	for i, interrupt := range interrupts {
		var result []byte
		if err := db.QueryRowContext(t.Context(), `SELECT result_proto FROM sampler_interrupt WHERE id = $1 AND result_json IS NULL`,
			intentID(i)).Scan(&result); err != nil {
			t.Fatal(err)
		}
		expectProto(t, interrupt.name, result, &intentrecord.TurnInterruptResult{}, interrupt.want)
	}
	if postgres.Count(t, db, `SELECT count(*) FROM sampler_interrupt WHERE id = $1 AND result_json IS NULL AND result_proto IS NULL`, pending) != 1 {
		t.Error("settled a pending turn interrupt")
	}
}

func TestIntentProtosRefuseUnknownShapes(t *testing.T) {
	for name, row := range map[string][2]string{
		"executor method": {"executor", `{"kind":"executor","method":"process/fixture","params":{}}`},
		"executor field":  {"executor", `{"kind":"executor","method":"process/read","params":{},"fixture":true}`},
		"cell call field": {"cell", `{"kind":"cell","call":{"call_id":"fixture-call","fixture":true}}`},
	} {
		t.Run(name, func(t *testing.T) {
			db := legacyFixture(t)
			postgres.Exec(t, db, `INSERT INTO sampler_intent(id,conversation_id,generation,effect_kind,request_json)
				VALUES ($1,$2,0,$3,$4::json)`, intentID(0), testConversation, row[0], row[1])
			enqueueProtoConversions(t, db)
			if err := pagedProtoConversions.RequireFinished("intent_protos", testBackgroundOptions)(t.Context(), db); err == nil {
				t.Fatal("converted an unknown shape")
			}
		})
	}
}

// Replacing a settled intent's result, as the conversion does, notifies nobody; settling one notifies its Session.
func TestIntentActivityNotifiesOnResolution(t *testing.T) {
	dsn := integrationDatabase.Clone(t)
	db := postgres.Open(t, dsn)
	if err := Up(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	replaced, settled := intentID(0), intentID(1)
	for i, session := range []string{"fixture-replaced", "fixture-settled"} {
		conversation := intentID(10 + i)
		postgres.Exec(t, db, `INSERT INTO sampler_conversation(id,api) VALUES ($1,'responses')`, conversation)
		postgres.Exec(t, db, `INSERT INTO sampler_session(id,conversation_id,service_spiffe_id,configuration,model,effort,source_id,cursor)
			VALUES ($1,$2,'spiffe://agentplane/fixture-sessions','','fixture-model','medium','fixture-source',0)`, session, conversation)
		postgres.Exec(t, db, `INSERT INTO sampler_intent(id,conversation_id,generation,effect_kind,request_proto)
			VALUES ($1,$2,0,'interrupt','')`, intentID(i), conversation)
	}
	postgres.Exec(t, db, `UPDATE sampler_intent SET result_json = '{}' WHERE id = $1`, replaced)
	listener := pq.NewListener(dsn, time.Second, time.Second, nil)
	defer listener.Close()
	if err := listener.Listen("central_sampler_activity"); err != nil {
		t.Fatal(err)
	}
	postgres.Exec(t, db, `UPDATE sampler_intent SET result_json = NULL, result_proto = '' WHERE id = $1`, replaced)
	postgres.Exec(t, db, `UPDATE sampler_intent SET result_proto = '' WHERE id = $1`, settled)
	// Notifications arrive in commit order, so the first one is the settled intent's.
	select {
	case notification := <-listener.Notify:
		if notification == nil || notification.Extra != "fixture-settled" {
			t.Fatalf("first activity notification %+v, want the settled intent's Session", notification)
		}
	case <-t.Context().Done():
		t.Fatal(t.Context().Err())
	}
}

func intentID(i int) string {
	return uuid.NewSHA1(uuid.NameSpaceOID, []byte{byte(i), byte(i >> 8)}).String()
}
