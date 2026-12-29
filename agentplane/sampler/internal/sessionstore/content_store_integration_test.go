package sessionstore

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	sessionpb "github.com/agentydragon/ducktape/agentplane/proto/session"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/content"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/providerrequest"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/sessionconfig"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/testsupport"
	"github.com/agentydragon/ducktape/agentplane/sampler/protocol"
	"github.com/agentydragon/ducktape/agentplane/sampler/providers/responses"
	"github.com/agentydragon/ducktape/agentplane/sampler/samplerconfig"
	"github.com/agentydragon/ducktape/agentplane/sampler/testing/wiretest"
	"github.com/agentydragon/ducktape/agentplane/testing/jsonassert"
	"github.com/agentydragon/ducktape/agentplane/testing/postgres"
	"github.com/google/uuid"
	"google.golang.org/protobuf/proto"
)

func openContentStoreSession(t *testing.T, store *Store, service string) (*Session, Owner) {
	t.Helper()
	request := &sessionconfig.Configuration{
		SessionId: uuid.NewString(),
		Spec:      &sessionpb.SessionSpec{Cwd: "/fixture", Model: "fixture-model"},
	}
	// Platform guidance embeds a session ID. Omit it so identical prompts
	// can exercise cross-service content sharing with identical wire bytes.
	testsupport.FillSessionConfigurationDefaults(request)
	session, err := store.CreateSession(t.Context(), request, service, protocol.APIStyleResponses, nil)
	if err != nil {
		t.Fatal(err)
	}
	owner := claim(t, store, session)
	return session, owner
}

func dispatchStoredResponsesRequest(t *testing.T, store *Store, owner Owner, encoding protocol.ExecEncoding) (string, []byte) {
	t.Helper()
	connection := &samplerconfig.Connection{BaseUrl: proto.String("https://provider.example.test")}
	config := &samplerconfig.Model{
		Connection: proto.String("fixture-connection"), ProviderModel: proto.String("fixture-provider-model"),
		Api: proto.String("responses"), Responses: &samplerconfig.Responses{ApiDialect: samplerconfig.ResponsesDialect_RESPONSES_DIALECT_STANDARD.Enum()}, ExecToolEncoding: testsupport.ExecToolEncoding(encoding),
	}
	intent := ProviderRequestIntent(PendingIntentSampling, connection, config)
	requestID, wire, err := store.Begin(t.Context(), owner, intent, &providerrequest.Preparation{Model: config}, providerAttemptTestPolicyPointer())
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Finish(t.Context(), owner, requestID, map[string]any{"status": "ok"}, nil, nil); err != nil {
		t.Fatal(err)
	}
	return requestID, wire
}

func contentRowCount(t *testing.T, store *Store, kind content.ContentKind) int {
	t.Helper()
	return postgres.Count(t, store.DB(), `SELECT COUNT(*) FROM sampler_content WHERE kind=$1`, string(kind))
}

func tableRowCount(t *testing.T, store *Store, table string) int {
	t.Helper()
	// The only callers pass fixed table names in this test file.
	return postgres.Count(t, store.DB(), `SELECT COUNT(*) FROM `+table)
}

func assertDispatchBoundaryUsesContentReferences(t *testing.T, store *Store, sessionID, requestID, prompt string) {
	t.Helper()
	entries, err := store.Events(t.Context(), sessionID, 0, 4096)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		boundary := entry.GetEvent().GetBoundaryRecord()
		if boundary == nil || boundary.GetCorrelationId() != requestID || boundary.GetBoundary() != "sampling" || boundary.GetDirection() != "dispatch" {
			continue
		}
		var payload map[string]json.RawMessage
		if err := json.Unmarshal(boundary.GetPayload(), &payload); err != nil {
			t.Fatalf("decode sampling dispatch boundary: %v", err)
		}
		if string(payload["request_id"]) != string(wiretest.MustMarshalJSON(t, requestID)) {
			t.Fatalf("dispatch omitted request ID: %s", boundary.GetPayload())
		}
		for _, key := range []string{"context_id", "profile_id", "source_context_id", "prefix_ids", "suffix_ids", "body", "wire_request"} {
			if _, present := payload[key]; present {
				t.Fatalf("dispatch exposed private storage field %q", key)
			}
		}
		if strings.Contains(string(boundary.GetPayload()), prompt) {
			t.Fatal("sampling dispatch journal duplicated the full user prompt")
		}
		return
	}
	t.Fatalf("no sampling dispatch BoundaryRecord for request %s", requestID)
}

func TestProviderRequestStorageHasLinearContextGrowthAndFrozenProfile(t *testing.T) {
	store := newTestStore(t)
	session, owner := openContentStoreSession(t, store, peertls.SessionsURI)
	const turns = 30
	var firstID, duplicateID, lastID string
	var firstWire, lastWire []byte
	for turn := 0; turn < turns; turn++ {
		prompt := fmt.Sprintf("Unique persistent-context prompt %02d.", turn)
		if err := store.AppendInput(t.Context(), owner, prompt); err != nil {
			t.Fatalf("append prompt %d: %v", turn, err)
		}
		// Later requests would declare different tools if the first profile
		// were not frozen. The native history contains only user messages.
		encoding := protocol.ExecEncodingFreeform
		if turn == 0 {
			encoding = protocol.ExecEncodingJSON
		}
		requestID, wire := dispatchStoredResponsesRequest(t, store, owner, encoding)
		if turn == 0 {
			firstID, firstWire = requestID, wire
			if !strings.Contains(string(wire), prompt) {
				t.Fatal("first request omitted the input")
			}
			// Identical requests have distinct authorization handles.
			var duplicateWire []byte
			duplicateID, duplicateWire = dispatchStoredResponsesRequest(t, store, owner, encoding)
			if duplicateID == firstID {
				t.Fatalf("identical requests reused intent ID %s", firstID)
			}
			jsonassert.RequireEqual(t, duplicateWire, firstWire)
		}
		if turn == turns-1 {
			lastID, lastWire = requestID, wire
		}
	}

	first, err := store.LoadProviderRequest(t.Context(), session.ID, session.OwnerKey, firstID)
	if err != nil {
		t.Fatalf("load original provider request: %v", err)
	}
	jsonassert.RequireEqual(t, first.Body, firstWire)
	duplicate, err := store.LoadProviderRequest(t.Context(), session.ID, session.OwnerKey, duplicateID)
	if err != nil {
		t.Fatalf("load duplicate provider request: %v", err)
	}
	jsonassert.RequireEqual(t, duplicate.Body, firstWire)
	last, err := store.LoadProviderRequest(t.Context(), session.ID, session.OwnerKey, lastID)
	if err != nil {
		t.Fatalf("load last provider request: %v", err)
	}
	jsonassert.RequireEqual(t, last.Body, lastWire)
	var restored struct {
		Instructions string                     `json:"instructions"`
		Tools        []responses.AdditionalTool `json:"tools"`
		Input        []json.RawMessage          `json:"input"`
	}
	if err := json.Unmarshal(last.Body, &restored); err != nil {
		t.Fatal(err)
	}
	if restored.Instructions != protocol.BaseInstructions || len(restored.Tools) != 1 || restored.Tools[0].Type != "function" || restored.Tools[0].Name != "exec" {
		t.Fatal("last request lost the original instructions or JSON exec tool")
	}
	if len(restored.Input) != turns {
		t.Fatalf("last request has %d inputs, want %d", len(restored.Input), turns)
	}
	for i, item := range restored.Input {
		if !strings.Contains(string(item), fmt.Sprintf("Unique persistent-context prompt %02d.", i)) {
			t.Fatalf("input %d lost its original prompt", i)
		}
	}

	if got := tableRowCount(t, store, "sampler_context"); got != turns {
		t.Fatalf("sampler_context rows=%d after %d append-only inputs, want linear count %d", got, turns, turns)
	}
	if got := contentRowCount(t, store, responses.ContentOpenAIItem); got != turns {
		t.Fatalf("item content rows=%d, want %d complete unique prompt items", got, turns)
	}
	if got := contentRowCount(t, store, content.ContentText); got != 1 {
		t.Fatalf("instruction content rows=%d, want one shared instruction", got)
	}
	if got := contentRowCount(t, store, responses.ContentOpenAITool); got != 1 {
		t.Fatalf("OpenAI tool content rows=%d, want one frozen shared definition", got)
	}
	assertDispatchBoundaryUsesContentReferences(t, store, session.ID, firstID, "Unique persistent-context prompt 00.")
}

func TestProviderRequestContentSharesAcrossAccountsAndReadsAreAuthorized(t *testing.T) {
	store := newTestStore(t)
	firstSession, firstOwner := openContentStoreSession(t, store, peertls.SessionsURI)
	secondSession, secondOwner := openContentStoreSession(t, store, peertls.AppURI)
	if err := store.AppendInput(t.Context(), firstOwner, "A prompt shared across accounts."); err != nil {
		t.Fatal(err)
	}
	firstID, firstWire := dispatchStoredResponsesRequest(t, store, firstOwner, protocol.ExecEncodingJSON)
	firstContentRows := tableRowCount(t, store, "sampler_content")
	firstContextRows := tableRowCount(t, store, "sampler_context")

	if err := store.AppendInput(t.Context(), secondOwner, "A prompt shared across accounts."); err != nil {
		t.Fatal(err)
	}
	secondID, secondWire := dispatchStoredResponsesRequest(t, store, secondOwner, protocol.ExecEncodingJSON)
	if firstID == secondID {
		t.Fatalf("separate sessions reused request ID %s", firstID)
	}
	jsonassert.RequireEqual(t, secondWire, firstWire)
	if got := tableRowCount(t, store, "sampler_content"); got != firstContentRows {
		t.Fatalf("identical cross-service request added content rows: before=%d after=%d", firstContentRows, got)
	}
	if got := tableRowCount(t, store, "sampler_context"); got != firstContextRows {
		t.Fatalf("identical cross-service input added context rows: before=%d after=%d", firstContextRows, got)
	}
	if got := contentRowCount(t, store, responses.ContentOpenAITool); got != 1 {
		t.Fatalf("shared tool content rows=%d, want one", got)
	}

	first, err := store.LoadProviderRequest(t.Context(), firstSession.ID, firstSession.OwnerKey, firstID)
	if err != nil {
		t.Fatalf("authorized request read failed: %v", err)
	}
	second, err := store.LoadProviderRequest(t.Context(), secondSession.ID, secondSession.OwnerKey, secondID)
	if err != nil {
		t.Fatalf("second authorized request read failed: %v", err)
	}
	if first.ProfileID != second.ProfileID {
		t.Fatalf("identical provider profiles did not share a content ID: %s != %s", first.ProfileID, second.ProfileID)
	}
	if first.Kind != PendingIntentSampling || first.API != protocol.APIStyleResponses ||
		first.Connection != "fixture-connection" || first.ProviderModel != "fixture-provider-model" {
		t.Fatal("retained request lost its sampling route")
	}
	jsonassert.RequireEqual(t, first.Body, firstWire)
	jsonassert.RequireEqual(t, second.Body, firstWire)
	if _, err := store.LoadProviderRequest(t.Context(), firstSession.ID, secondSession.OwnerKey, firstID); !errors.Is(err, protocol.ErrMissing) {
		t.Fatalf("foreign service request read error=%v, want ErrMissing", err)
	}
	if _, err := store.LoadProviderRequest(t.Context(), secondSession.ID, secondSession.OwnerKey, firstID); !errors.Is(err, protocol.ErrMissing) {
		t.Fatalf("foreign session request read error=%v, want ErrMissing", err)
	}
}

func responseContextForTest(t *testing.T, items []responses.Item) *responses.Context {
	t.Helper()
	state := &responses.Context{}
	records := make([]json.RawMessage, 0, len(items))
	for _, item := range items {
		records = append(records, wiretest.MustMarshalJSON(t, item))
	}
	if err := state.AppendRecords(records); err != nil {
		t.Fatal(err)
	}
	return state
}
