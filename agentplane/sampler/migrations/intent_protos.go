package migrations

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/agentydragon/ducktape/agentplane/env/api/executorpb"
	"github.com/agentydragon/ducktape/agentplane/postgres/background"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/executorintent"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/intentrecord"
	"github.com/google/uuid"
	"github.com/lib/pq"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"
)

// The intent conversions rewrite the JSON requests and results that releases before Dec 31, 2026 stored in
// sampler_intent and sampler_interrupt as the protos today's writers store. Every writer stores protos when they
// are enqueued. Success payloads keep their content. A result that settled an intent without one (rejected,
// abandoned, interrupted) keeps what the Sampler reads from it: a rejection's reason and dispatch report, an
// interrupt's cleanup state and stops, an abandoned attempt's failure and retry fields. Executor intents keep only
// their operation and outcome. An unknown shape fails the batch instead of guessing.

// rowKey is a sampler_intent or sampler_interrupt primary key.
type rowKey struct {
	ID uuid.UUID `json:"id"`
}

// jsonRowPage selects the next page keys of table after the cursor and returns those whose request_json or
// result_json is set, stopping after the first one past maxStoredBytes of stored JSON.
func jsonRowPage(ctx context.Context, tx *sql.Tx, table string, after *rowKey, page int, maxStoredBytes int64,
	step *background.Step[rowKey],
) (pq.StringArray, error) {
	var start uuid.UUID // The nil UUID precedes every ID.
	if after != nil {
		start = after.ID
	}
	jsonColumns := "COALESCE(pg_column_size(result_json), 0)"
	if table == "sampler_intent" {
		jsonColumns += " + COALESCE(pg_column_size(request_json), 0)"
	}
	rows, err := tx.QueryContext(ctx, fmt.Sprintf(`SELECT id, %s FROM %s WHERE id > $1 ORDER BY id LIMIT $2`, jsonColumns, table),
		start, page)
	if err != nil {
		return nil, err
	}
	var pending pq.StringArray
	var storedBytes int64
	for storedBytes <= maxStoredBytes && rows.Next() {
		var key rowKey
		var size int64
		if err := rows.Scan(&key.ID, &size); err != nil {
			rows.Close()
			return nil, err
		}
		step.Next = &key
		if size > 0 {
			pending = append(pending, key.ID.String())
			storedBytes += size
		}
	}
	return pending, errors.Join(rows.Err(), rows.Close())
}

// convertedRow is a row's converted request and result; nil where the row has no JSON to replace.
type convertedRow struct {
	id              string
	request, result []byte
}

// updateConvertedRows stores the converted rows of table. A request or result is replaced only where its JSON is
// still set, so a value a serving writer stored stays.
func updateConvertedRows(ctx context.Context, tx *sql.Tx, table string, converted []convertedRow) (int64, error) {
	var ids pq.StringArray
	var requests, results pq.ByteaArray
	for _, row := range converted {
		ids, requests, results = append(ids, row.id), append(requests, row.request), append(results, row.result)
	}
	set := "result_json = NULL, result_proto = CASE WHEN t.result_json IS NULL THEN t.result_proto ELSE u.result END"
	if table == "sampler_intent" {
		set += ", request_json = NULL, request_proto = CASE WHEN t.request_json IS NULL THEN t.request_proto ELSE u.request END"
	}
	updated, err := tx.ExecContext(ctx, fmt.Sprintf(`UPDATE %s t SET %s
		FROM unnest($1::uuid[], $2::bytea[], $3::bytea[]) AS u(id, request, result) WHERE t.id = u.id`, table, set),
		ids, requests, results)
	if err != nil {
		return 0, err
	}
	return updated.RowsAffected()
}

// intentProtos converts the JSON requests and results of sampler_intent rows, page keys per batch, cut short once
// their stored JSON passes maxStoredBytes. A provider result is read by its recipe's API.
//
// Settled rows change only when an interrupt overwrites a pending intent's result, which takes the row lock.
func intentProtos(page int, maxStoredBytes int64) background.Batch[rowKey] {
	return func(ctx context.Context, tx *sql.Tx, after *rowKey) (background.Step[rowKey], error) {
		var step background.Step[rowKey]
		pending, err := jsonRowPage(ctx, tx, "sampler_intent", after, page, maxStoredBytes, &step)
		if err != nil || len(pending) == 0 {
			return step, err
		}
		rows, err := tx.QueryContext(ctx, `SELECT i.id, i.effect_kind, i.request_json::text, i.result_json::text, r.api
			FROM sampler_intent i JOIN unnest($1::uuid[]) AS k(id) USING (id)
			LEFT JOIN sampler_provider_attempt a ON a.intent_id = i.id
			LEFT JOIN sampler_request_recipe r ON r.step_id = a.step_id AND r.recipe_id = a.recipe_id
			WHERE i.request_json IS NOT NULL OR i.result_json IS NOT NULL
			FOR UPDATE OF i SKIP LOCKED`, pending)
		if err != nil {
			return step, err
		}
		var converted []convertedRow
		for rows.Next() {
			var row convertedRow
			var kind string
			var request, result, api sql.NullString
			if err := rows.Scan(&row.id, &kind, &request, &result, &api); err != nil {
				rows.Close()
				return step, err
			}
			if err := row.convertIntent(kind, request, result, api.String); err != nil {
				rows.Close()
				return step, fmt.Errorf("convert %s intent %s: %w", kind, row.id, err)
			}
			converted = append(converted, row)
		}
		if err := errors.Join(rows.Err(), rows.Close()); err != nil {
			return step, err
		}
		step.Skipped = int64(len(pending) - len(converted))
		if len(converted) == 0 {
			return step, nil
		}
		step.Rows, err = updateConvertedRows(ctx, tx, "sampler_intent", converted)
		return step, err
	}
}

// interruptProtos converts the JSON results of sampler_interrupt rows, page keys per batch.
func interruptProtos(page int, maxStoredBytes int64) background.Batch[rowKey] {
	return func(ctx context.Context, tx *sql.Tx, after *rowKey) (background.Step[rowKey], error) {
		var step background.Step[rowKey]
		pending, err := jsonRowPage(ctx, tx, "sampler_interrupt", after, page, maxStoredBytes, &step)
		if err != nil || len(pending) == 0 {
			return step, err
		}
		rows, err := tx.QueryContext(ctx, `SELECT i.id, i.result_json::text
			FROM sampler_interrupt i JOIN unnest($1::uuid[]) AS k(id) USING (id)
			WHERE i.result_json IS NOT NULL FOR UPDATE OF i SKIP LOCKED`, pending)
		if err != nil {
			return step, err
		}
		var converted []convertedRow
		for rows.Next() {
			var row convertedRow
			var result string
			if err := rows.Scan(&row.id, &result); err != nil {
				rows.Close()
				return step, err
			}
			if row.result, err = convertTurnInterruptResult(result); err != nil {
				rows.Close()
				return step, fmt.Errorf("convert turn interrupt %s: %w", row.id, err)
			}
			converted = append(converted, row)
		}
		if err := errors.Join(rows.Err(), rows.Close()); err != nil {
			return step, err
		}
		step.Skipped = int64(len(pending) - len(converted))
		if len(converted) == 0 {
			return step, nil
		}
		step.Rows, err = updateConvertedRows(ctx, tx, "sampler_interrupt", converted)
		return step, err
	}
}

func (row *convertedRow) convertIntent(kind string, request, result sql.NullString, api string) error {
	if request.Valid {
		message, err := convertIntentRequest(kind, request.String)
		if err != nil {
			return fmt.Errorf("request: %w", err)
		}
		if row.request, err = marshal(message); err != nil {
			return err
		}
	}
	if result.Valid {
		message, err := convertIntentResult(kind, result.String, api)
		if err != nil {
			return fmt.Errorf("result: %w", err)
		}
		if row.result, err = marshal(message); err != nil {
			return err
		}
	}
	return nil
}

// marshal stores an empty message as zero bytes, never NULL.
func marshal(message proto.Message) ([]byte, error) {
	return proto.MarshalOptions{Deterministic: true}.MarshalAppend([]byte{}, message)
}

func convertIntentRequest(kind, wire string) (proto.Message, error) {
	switch kind {
	case "executor":
		var legacy struct {
			Kind   string `json:"kind"`
			Method string `json:"method"`
			// Only an initialize recorded these; incarnation_rebind_from when it moved its Session to a new
			// incarnation of the Environment.
			ExecutionScope        json.RawMessage `json:"execution_scope"`
			ResumeSessionID       json.RawMessage `json:"resume_session_id"`
			IncarnationRebindFrom json.RawMessage `json:"incarnation_rebind_from"`
			Params                json.RawMessage `json:"params"`
		}
		if err := decodeStrict(wire, &legacy); err != nil {
			return nil, err
		}
		return executorRequest(legacy.Method)
	case "tool":
		var legacy struct {
			Kind              string `json:"kind"`
			CellID            string `json:"cell_id"`
			RuntimeToolCallID string `json:"runtime_tool_call_id"`
			ToolName          struct {
				Name      string  `json:"name"`
				Namespace *string `json:"namespace"`
			} `json:"tool_name"`
			ToolKind string          `json:"tool_kind"`
			Input    json.RawMessage `json:"input"`
		}
		if err := decodeStrict(wire, &legacy); err != nil {
			return nil, err
		}
		return &intentrecord.ToolRequest{
			CellId: legacy.CellID, RuntimeToolCallId: legacy.RuntimeToolCallID, ToolName: legacy.ToolName.Name,
			ToolNamespace: legacy.ToolName.Namespace, ToolKind: legacy.ToolKind, Input: legacy.Input,
		}, nil
	case "cell":
		var legacy struct {
			Kind       string         `json:"kind"`
			Call       legacyToolCall `json:"call"`
			Dispatched *bool          `json:"dispatched"`
		}
		if err := decodeStrict(wire, &legacy); err != nil {
			return nil, err
		}
		return &intentrecord.CellRequest{Call: legacy.Call.proto(), Dispatched: legacy.Dispatched}, nil
	case "interrupt_process":
		var legacy struct {
			Kind      string `json:"kind"`
			SessionID string `json:"session_id"`
		}
		if err := decodeStrict(wire, &legacy); err != nil {
			return nil, err
		}
		return &intentrecord.ProcessInterruptRequest{ProcessId: legacy.SessionID}, nil
	case "interrupt":
		var legacy struct {
			Kind     string   `json:"kind"`
			Requests []string `json:"requests"`
		}
		if err := decodeStrict(wire, &legacy); err != nil {
			return nil, err
		}
		return &intentrecord.InterruptRequest{InterruptIds: legacy.Requests}, nil
	case "sampling", "compaction":
		// Releases before recipes recorded a request without a provider call as the intent's own JSON.
		var legacy struct {
			Kind string `json:"kind"`
		}
		if err := decodeStrict(wire, &legacy); err != nil {
			return nil, err
		}
		return &intentrecord.NoProviderRequest{}, nil
	default:
		return nil, fmt.Errorf("unknown kind")
	}
}

// executorRequest is the request of an executor wire method without its parameters.
func executorRequest(method string) (*executorintent.Request, error) {
	request := &executorintent.Request{}
	switch method {
	case "initialize":
		request.Operation = &executorintent.Request_OpenSession{OpenSession: &executorpb.OpenSessionRequest{}}
	case "process/start":
		request.Operation = &executorintent.Request_StartProcess{StartProcess: &executorpb.StartProcessRequest{}}
	case "process/read":
		request.Operation = &executorintent.Request_ReadProcess{ReadProcess: &executorpb.ReadProcessRequest{}}
	case "process/write":
		request.Operation = &executorintent.Request_WriteProcess{WriteProcess: &executorpb.WriteProcessRequest{}}
	case "process/signal":
		request.Operation = &executorintent.Request_SignalProcess{SignalProcess: &executorpb.SignalProcessRequest{}}
	case "process/terminate":
		request.Operation = &executorintent.Request_TerminateProcess{TerminateProcess: &executorpb.TerminateProcessRequest{}}
	case "fs/getMetadata":
		request.Operation = &executorintent.Request_GetFileMetadata{GetFileMetadata: &executorpb.GetFileMetadataRequest{}}
	case "fs/open":
		request.Operation = &executorintent.Request_OpenFile{OpenFile: &executorpb.OpenFileRequest{}}
	case "fs/readBlock":
		request.Operation = &executorintent.Request_ReadFile{ReadFile: &executorpb.ReadFileRequest{}}
	case "fs/close":
		request.Operation = &executorintent.Request_CloseFile{CloseFile: &executorpb.CloseFileRequest{}}
	default:
		return nil, fmt.Errorf("unknown executor method %q", method)
	}
	return request, nil
}

// legacyToolCall is a protocol.ToolInvocation as JSON.
type legacyToolCall struct {
	Encoding     string `json:"encoding"`
	CallID       string `json:"call_id"`
	Name         string `json:"name"`
	Input        string `json:"input"`
	SourceRecord int64  `json:"source_record"`
}

func (call legacyToolCall) proto() *intentrecord.ToolCall {
	return &intentrecord.ToolCall{
		Encoding: call.Encoding, CallId: call.CallID, Name: call.Name, Input: call.Input, SourceRecord: call.SourceRecord,
	}
}

// resultStatus is the status a JSON result settled by the Sampler itself carried; empty for an outcome.
func resultStatus(wire string) (string, error) {
	var probe struct {
		Status *string `json:"status"`
	}
	if err := json.Unmarshal([]byte(wire), &probe); err != nil {
		return "", err
	}
	if probe.Status == nil {
		return "", nil
	}
	if *probe.Status == "" {
		return "", errors.New("empty status")
	}
	return *probe.Status, nil
}

func convertIntentResult(kind, wire, api string) (proto.Message, error) {
	status, err := resultStatus(wire)
	if err != nil {
		return nil, err
	}
	switch kind {
	case "executor":
		return executorResult(status, wire)
	case "tool":
		return toolResult(status, wire)
	case "cell":
		return cellResult(status, wire)
	case "interrupt_process":
		return processInterruptResult(status, wire)
	case "interrupt":
		return decodeInterruptResult(wire)
	case "sampling", "compaction":
		return providerResult(status, wire, api)
	default:
		return nil, fmt.Errorf("unknown kind")
	}
}

var legacyExecutorOutcomes = map[string]executorintent.Outcome{
	"completed":      executorintent.Outcome_OUTCOME_COMPLETED,
	"rejected":       executorintent.Outcome_OUTCOME_REJECTED,
	"not_dispatched": executorintent.Outcome_OUTCOME_NOT_DISPATCHED,
	"unknown":        executorintent.Outcome_OUTCOME_UNKNOWN,
}

// legacyFailure is the part of an executor failure's JSON evidence that the conversions keep. Its status was
// abandoned; remote_outcome is the request's effect and method its operation.
type legacyFailure struct {
	Method        *string `json:"method"`
	Message       string  `json:"message"`
	RemoteOutcome string  `json:"remote_outcome"`
}

// executorResult keeps an executor result's outcome only: an executor response's own, the remote outcome of a
// failure, or unknown for a request that recovery abandoned after its host was lost or an interrupt ended.
func executorResult(status, wire string) (*executorintent.Result, error) {
	var legacy struct {
		Outcome *string `json:"outcome"`
		legacyFailure
	}
	if err := json.Unmarshal([]byte(wire), &legacy); err != nil {
		return nil, err
	}
	unknown := executorintent.Outcome_OUTCOME_UNKNOWN
	switch {
	case legacy.Outcome != nil:
		// A response's status, such as a write's "accepted", is the executor's own.
		outcome, ok := legacyExecutorOutcomes[*legacy.Outcome]
		if !ok {
			return nil, fmt.Errorf("unknown executor outcome %q", *legacy.Outcome)
		}
		return &executorintent.Result{Outcome: outcome}, nil
	case status == "abandoned" && legacy.Method != nil:
		outcome, ok := legacyExecutorOutcomes[legacy.RemoteOutcome]
		if !ok {
			return nil, fmt.Errorf("unknown remote outcome %q", legacy.RemoteOutcome)
		}
		return &executorintent.Result{Outcome: outcome}, nil
	case status == "abandoned":
		return &executorintent.Result{Outcome: unknown, Detail: &executorintent.Result_Abandoned{Abandoned: &executorintent.Abandoned{}}}, nil
	case status == "interrupted":
		return &executorintent.Result{Outcome: unknown, Detail: &executorintent.Result_Interrupted{Interrupted: &executorintent.Interrupted{}}}, nil
	default:
		return nil, fmt.Errorf("executor result with status %q and no outcome", status)
	}
}

// toolResult keeps a tool's output, a refusal's message and the message of a failed executor operation, which is
// what the cell received.
func toolResult(status, wire string) (*intentrecord.ToolResult, error) {
	switch status {
	case "abandoned":
		var failure legacyFailure
		if err := json.Unmarshal([]byte(wire), &failure); err != nil {
			return nil, err
		}
		if failure.Method != nil {
			return &intentrecord.ToolResult{Outcome: &intentrecord.ToolResult_ExecutionFailure{
				ExecutionFailure: &executorintent.ExecutionFailure{Message: failure.Message},
			}}, nil
		}
		return &intentrecord.ToolResult{Outcome: &intentrecord.ToolResult_Abandoned{Abandoned: &intentrecord.Abandoned{}}}, nil
	case "interrupted":
		return &intentrecord.ToolResult{Outcome: &intentrecord.ToolResult_Interrupted{Interrupted: &intentrecord.Interrupted{}}}, nil
	case "":
	default:
		return nil, fmt.Errorf("unknown status %q", status)
	}
	var refusal struct {
		Error string `json:"error"`
	}
	if decodeStrict(wire, &refusal) == nil && refusal.Error != "" {
		return &intentrecord.ToolResult{Outcome: &intentrecord.ToolResult_Error{Error: refusal.Error}}, nil
	}
	// An older release's failed executor operation, whose error the cell received.
	var failure struct {
		Error              string          `json:"error"`
		AutomaticReplay    bool            `json:"automatic_replay"`
		ExecutionSessionID string          `json:"execution_session_id"`
		ExecutorIntentID   string          `json:"executor_intent_id"`
		ProcessID          string          `json:"process_id"`
		RemoteOutcome      json.RawMessage `json:"remote_outcome"`
	}
	if decodeStrict(wire, &failure) == nil && failure.Error != "" && failure.RemoteOutcome != nil {
		return &intentrecord.ToolResult{Outcome: &intentrecord.ToolResult_ExecutionFailure{
			ExecutionFailure: &executorintent.ExecutionFailure{Message: failure.Error},
		}}, nil
	}
	var image struct {
		ImageURL string `json:"image_url"`
		Detail   string `json:"detail"`
	}
	if decodeStrict(wire, &image) == nil && image.ImageURL != "" {
		return &intentrecord.ToolResult{Outcome: &intentrecord.ToolResult_ViewedImage{
			ViewedImage: &intentrecord.ViewedImage{ImageUrl: image.ImageURL, Detail: image.Detail},
		}}, nil
	}
	return &intentrecord.ToolResult{Outcome: &intentrecord.ToolResult_Output{Output: []byte(wire)}}, nil
}

func cellResult(status, wire string) (*intentrecord.CellResult, error) {
	switch status {
	case "":
		var legacy struct {
			CallID     string          `json:"call_id"`
			Output     json.RawMessage `json:"output"`
			Success    *bool           `json:"success"`
			Dispatched *bool           `json:"dispatched"`
			HostError  *struct {
				Status           string `json:"status"`
				Method           string `json:"method"`
				Phase            string `json:"phase"`
				Message          string `json:"message"`
				ExecutionStarted *bool  `json:"execution_started"`
			} `json:"code_mode_host_response"`
		}
		if err := decodeStrict(wire, &legacy); err != nil {
			return nil, err
		}
		output := &intentrecord.CellOutput{Output: legacy.Output, Success: legacy.Success, Dispatched: legacy.Dispatched}
		if e := legacy.HostError; e != nil {
			output.HostError = &intentrecord.CodeModeHostError{
				Method: e.Method, Phase: e.Phase, Message: e.Message, ExecutionStarted: e.ExecutionStarted,
			}
		}
		return &intentrecord.CellResult{Outcome: &intentrecord.CellResult_Output{Output: output}}, nil
	case "rejected":
		rejection, err := legacyRejection(wire)
		if err != nil {
			return nil, err
		}
		return &intentrecord.CellResult{Outcome: &intentrecord.CellResult_Rejected{Rejected: rejection}}, nil
	case "abandoned":
		return &intentrecord.CellResult{Outcome: &intentrecord.CellResult_Abandoned{Abandoned: &intentrecord.Abandoned{}}}, nil
	case "interrupted", "effects_unknown":
		interrupted, err := legacyInterrupted(wire)
		if err != nil {
			return nil, err
		}
		return &intentrecord.CellResult{Outcome: &intentrecord.CellResult_Interrupted{Interrupted: interrupted}}, nil
	default:
		return nil, fmt.Errorf("unknown status %q", status)
	}
}

func processInterruptResult(status, wire string) (*intentrecord.ProcessInterruptResult, error) {
	switch status {
	case "":
		var legacy struct {
			ExitObserved bool                `json:"exit_observed"`
			Result       legacyExitedProcess `json:"result"`
		}
		if err := decodeStrict(wire, &legacy); err != nil {
			return nil, err
		}
		if !legacy.ExitObserved {
			return nil, errors.New("a settled process interrupt without an observed exit")
		}
		return &intentrecord.ProcessInterruptResult{Outcome: &intentrecord.ProcessInterruptResult_Exited{Exited: legacy.Result.proto()}}, nil
	case "abandoned":
		return &intentrecord.ProcessInterruptResult{Outcome: &intentrecord.ProcessInterruptResult_Abandoned{Abandoned: &intentrecord.Abandoned{}}}, nil
	case "interrupted":
		return &intentrecord.ProcessInterruptResult{Outcome: &intentrecord.ProcessInterruptResult_Interrupted{Interrupted: &intentrecord.Interrupted{}}}, nil
	default:
		return nil, fmt.Errorf("unknown status %q", status)
	}
}

type legacyExitedProcess struct {
	Output   string `json:"output"`
	ExitCode *int32 `json:"exit_code"`
}

func (exited legacyExitedProcess) proto() *intentrecord.ExitedProcess {
	return &intentrecord.ExitedProcess{Output: exited.Output, ExitCode: exited.ExitCode}
}

// legacyInterruptResult is an interrupt's JSON result. status, provider_completion_unknown and
// partial_effects_possible were derived from the rest.
type legacyInterruptResult struct {
	Status                    string                       `json:"status"`
	ProviderCancelled         bool                         `json:"provider_cancelled"`
	ProviderCompletionUnknown bool                         `json:"provider_completion_unknown"`
	PartialEffectsPossible    bool                         `json:"partial_effects_possible"`
	Cells                     map[string]legacyCellStop    `json:"cells"`
	Processes                 map[string]legacyProcessStop `json:"processes"`
	CleanupComplete           *bool                        `json:"cleanup_complete"`
	CleanupError              string                       `json:"cleanup_error"`
}

type legacyCellStop struct {
	Stopped *bool  `json:"stopped"`
	Error   string `json:"error"`
}

type legacyProcessStop struct {
	ExitObserved   bool                 `json:"exit_observed"`
	EffectsUnknown bool                 `json:"effects_unknown"`
	Result         *legacyExitedProcess `json:"result"`
	Error          string               `json:"error"`
}

func (legacy *legacyInterruptResult) proto() (*intentrecord.InterruptResult, error) {
	if legacy.CleanupComplete == nil {
		return nil, errors.New("interrupt result without cleanup_complete")
	}
	result := &intentrecord.InterruptResult{
		ProviderCancelled: legacy.ProviderCancelled, CleanupComplete: *legacy.CleanupComplete, CleanupError: legacy.CleanupError,
	}
	for id, cell := range legacy.Cells {
		if result.Cells == nil {
			result.Cells = map[string]*intentrecord.CellStop{}
		}
		switch {
		case cell.Stopped != nil && cell.Error == "":
			result.Cells[id] = &intentrecord.CellStop{Outcome: &intentrecord.CellStop_Stopped{Stopped: *cell.Stopped}}
		case cell.Stopped == nil && cell.Error != "":
			result.Cells[id] = &intentrecord.CellStop{Outcome: &intentrecord.CellStop_Error{Error: cell.Error}}
		default:
			return nil, fmt.Errorf("cell %s stop has neither or both of stopped and error", id)
		}
	}
	for id, process := range legacy.Processes {
		if result.Processes == nil {
			result.Processes = map[string]*intentrecord.ProcessStop{}
		}
		switch {
		case process.ExitObserved && process.Result != nil && process.Error == "":
			result.Processes[id] = &intentrecord.ProcessStop{Outcome: &intentrecord.ProcessStop_Exited{Exited: process.Result.proto()}}
		case !process.ExitObserved && process.Result == nil && process.Error != "":
			result.Processes[id] = &intentrecord.ProcessStop{Outcome: &intentrecord.ProcessStop_Error{Error: process.Error}}
		default:
			return nil, fmt.Errorf("process %s stop is neither an observed exit nor an error", id)
		}
	}
	return result, nil
}

func decodeInterruptResult(wire string) (*intentrecord.InterruptResult, error) {
	var legacy legacyInterruptResult
	if err := decodeStrict(wire, &legacy); err != nil {
		return nil, err
	}
	return legacy.proto()
}

// legacyInterrupted is a pending intent's result when an interrupt ended its turn: status interrupted or
// effects_unknown plus the interrupt's result, or status interrupted alone for other unresolved work.
func legacyInterrupted(wire string) (*intentrecord.Interrupted, error) {
	var probe map[string]json.RawMessage
	if err := json.Unmarshal([]byte(wire), &probe); err != nil {
		return nil, err
	}
	if _, ok := probe["cleanup_complete"]; !ok {
		var bare struct {
			Status                 string `json:"status"`
			PartialEffectsPossible bool   `json:"partial_effects_possible"`
		}
		if err := decodeStrict(wire, &bare); err != nil {
			return nil, err
		}
		return &intentrecord.Interrupted{}, nil
	}
	turn, err := decodeInterruptResult(wire)
	if err != nil {
		return nil, err
	}
	return &intentrecord.Interrupted{Turn: turn}, nil
}

// legacyRejection keeps a rejection's reason and dispatch report, which recovery reads, and the outputs the model
// received for its pending calls.
func legacyRejection(wire string) (*intentrecord.Rejection, error) {
	var legacy struct {
		Reason        string `json:"reason"`
		Dispatched    *bool  `json:"dispatched"`
		NotDispatched []struct {
			CallID string          `json:"call_id"`
			Output json.RawMessage `json:"output"`
		} `json:"not_dispatched"`
	}
	if err := json.Unmarshal([]byte(wire), &legacy); err != nil {
		return nil, err
	}
	rejection := &intentrecord.Rejection{Failure: &intentrecord.Failure{Reason: legacy.Reason, Dispatched: legacy.Dispatched}}
	for _, call := range legacy.NotDispatched {
		rejection.NotDispatched = append(rejection.NotDispatched, &intentrecord.UndispatchedCall{CallId: call.CallID, Output: call.Output})
	}
	return rejection, nil
}

var (
	legacyFailureClasses = map[string]intentrecord.ProviderFailureClass{
		"transient":   intentrecord.ProviderFailureClass_PROVIDER_FAILURE_CLASS_TRANSIENT,
		"permanent":   intentrecord.ProviderFailureClass_PROVIDER_FAILURE_CLASS_PERMANENT,
		"interrupted": intentrecord.ProviderFailureClass_PROVIDER_FAILURE_CLASS_INTERRUPTED,
		"draining":    intentrecord.ProviderFailureClass_PROVIDER_FAILURE_CLASS_DRAINING,
	}
	legacyRetrySuppressions = map[string]intentrecord.ProviderRetrySuppression{
		"host_loss":   intentrecord.ProviderRetrySuppression_PROVIDER_RETRY_SUPPRESSION_HOST_LOSS,
		"interrupted": intentrecord.ProviderRetrySuppression_PROVIDER_RETRY_SUPPRESSION_INTERRUPTED,
	}
)

func providerResult(status, wire, api string) (*intentrecord.ProviderResult, error) {
	switch status {
	case "":
		return providerOutcome(wire, api)
	case "rejected":
		rejection, err := legacyRejection(wire)
		if err != nil {
			return nil, err
		}
		return &intentrecord.ProviderResult{Outcome: &intentrecord.ProviderResult_Rejected{Rejected: rejection}}, nil
	case "abandoned":
		var legacy struct {
			Status                    string     `json:"status"`
			AutomaticReplay           bool       `json:"automatic_replay"`
			OutputCommitted           bool       `json:"output_committed"`
			ProviderCompletionUnknown bool       `json:"provider_completion_unknown"`
			RemoteOutcome             string     `json:"remote_outcome"`
			FailureClass              string     `json:"failure_class"`
			FailureReason             string     `json:"failure_reason"`
			CapacityRetryUntil        *time.Time `json:"capacity_retry_until"`
			RetrySuppressed           string     `json:"provider_retry_suppressed"`
		}
		if err := decodeStrict(wire, &legacy); err != nil {
			return nil, err
		}
		abandoned := &intentrecord.ProviderAbandoned{FailureReason: legacy.FailureReason}
		if legacy.FailureClass != "" {
			class, ok := legacyFailureClasses[legacy.FailureClass]
			if !ok {
				return nil, fmt.Errorf("unknown failure class %q", legacy.FailureClass)
			}
			abandoned.FailureClass = class
		}
		if legacy.RetrySuppressed != "" {
			suppression, ok := legacyRetrySuppressions[legacy.RetrySuppressed]
			if !ok {
				return nil, fmt.Errorf("unknown retry suppression %q", legacy.RetrySuppressed)
			}
			abandoned.RetrySuppression = suppression
		}
		if legacy.CapacityRetryUntil != nil {
			abandoned.CapacityRetryUntil = timestamppb.New(*legacy.CapacityRetryUntil)
		}
		return &intentrecord.ProviderResult{Outcome: &intentrecord.ProviderResult_Abandoned{Abandoned: abandoned}}, nil
	case "interrupted", "effects_unknown":
		interrupted, err := legacyInterrupted(wire)
		if err != nil {
			return nil, err
		}
		return &intentrecord.ProviderResult{Outcome: &intentrecord.ProviderResult_Interrupted{Interrupted: interrupted}}, nil
	default:
		return nil, fmt.Errorf("unknown status %q", status)
	}
}

// providerOutcome is a provider's own result in its API's JSON. A null response or usage is stored empty.
func providerOutcome(wire, api string) (*intentrecord.ProviderResult, error) {
	payload := func(value json.RawMessage) []byte {
		if string(value) == "null" {
			return nil
		}
		return value
	}
	switch api {
	case "responses":
		var legacy struct {
			Response json.RawMessage `json:"response"`
		}
		if err := decodeStrict(wire, &legacy); err != nil {
			return nil, err
		}
		return &intentrecord.ProviderResult{Outcome: &intentrecord.ProviderResult_Responses{
			Responses: &intentrecord.ResponsesResult{Response: payload(legacy.Response)},
		}}, nil
	case "anthropic_messages":
		var legacy struct {
			ContextTokens     *int32          `json:"context_tokens"`
			HTTPStatus        int32           `json:"http_status"`
			ProviderRequestID string          `json:"provider_request_id"`
			Response          json.RawMessage `json:"response"`
			// A compaction from Nov 13 to Dec 22 also recorded the compacted context, which its conversation took over.
			Replacement json.RawMessage `json:"replacement"`
		}
		if err := decodeStrict(wire, &legacy); err != nil {
			return nil, err
		}
		return &intentrecord.ProviderResult{Outcome: &intentrecord.ProviderResult_Anthropic{Anthropic: &intentrecord.AnthropicResult{
			ContextTokens: legacy.ContextTokens, HttpStatus: legacy.HTTPStatus, ProviderRequestId: legacy.ProviderRequestID,
			Response: payload(legacy.Response),
		}}}, nil
	case "chat_completions":
		var legacy struct {
			ID           string          `json:"id"`
			FinishReason string          `json:"finish_reason"`
			Usage        json.RawMessage `json:"usage"`
		}
		if err := decodeStrict(wire, &legacy); err != nil {
			return nil, err
		}
		return &intentrecord.ProviderResult{Outcome: &intentrecord.ProviderResult_ChatCompletions{ChatCompletions: &intentrecord.ChatCompletionsResult{
			Id: legacy.ID, FinishReason: legacy.FinishReason, Usage: payload(legacy.Usage),
		}}}, nil
	case "":
		return nil, errors.New("provider result without a recipe")
	default:
		return nil, fmt.Errorf("unknown API %q", api)
	}
}

func convertTurnInterruptResult(wire string) ([]byte, error) {
	status, err := resultStatus(wire)
	if err != nil {
		return nil, err
	}
	var result *intentrecord.TurnInterruptResult
	switch status {
	case "interrupted", "effects_unknown":
		applied, err := decodeInterruptResult(wire)
		if err != nil {
			return nil, err
		}
		result = &intentrecord.TurnInterruptResult{Outcome: &intentrecord.TurnInterruptResult_Applied{Applied: applied}}
	case "not_applied":
		var legacy struct {
			Status     string `json:"status"`
			Reason     string `json:"reason"`
			TurnResult string `json:"turn_result"`
		}
		if err := decodeStrict(wire, &legacy); err != nil {
			return nil, err
		}
		switch legacy.Reason {
		case "target turn ended":
			ended, ok := legacyTurnResults[legacy.TurnResult]
			if !ok {
				return nil, fmt.Errorf("unknown turn result %q", legacy.TurnResult)
			}
			result = &intentrecord.TurnInterruptResult{Outcome: &intentrecord.TurnInterruptResult_TargetTurnEnded{TargetTurnEnded: ended}}
		case "owner completed before observing request":
			result = &intentrecord.TurnInterruptResult{Outcome: &intentrecord.TurnInterruptResult_OwnerReleased{OwnerReleased: &intentrecord.OwnerReleased{}}}
		default:
			return nil, fmt.Errorf("unknown reason %q", legacy.Reason)
		}
	default:
		return nil, fmt.Errorf("unknown status %q", status)
	}
	return marshal(result)
}

var legacyTurnResults = map[string]intentrecord.TurnResult{
	"done":            intentrecord.TurnResult_TURN_RESULT_DONE,
	"interrupted":     intentrecord.TurnResult_TURN_RESULT_INTERRUPTED,
	"effects_unknown": intentrecord.TurnResult_TURN_RESULT_EFFECTS_UNKNOWN,
	"compact":         intentrecord.TurnResult_TURN_RESULT_COMPACT,
	"failed":          intentrecord.TurnResult_TURN_RESULT_FAILED,
}
