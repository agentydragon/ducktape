// Package storetest provides PostgreSQL session fixtures for sampler integration tests.
package storetest

import (
	"database/sql"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	commandpb "github.com/agentydragon/ducktape/agentplane/proto/command"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/executorintent"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/intentrecord"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/sessionconfig"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/sessionstore"
	samplersettings "github.com/agentydragon/ducktape/agentplane/sampler/internal/settings"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/testsupport"
	"github.com/agentydragon/ducktape/agentplane/sampler/protocol"
	"github.com/agentydragon/ducktape/agentplane/sampler/providers/responses"
	"github.com/agentydragon/ducktape/agentplane/sampler/samplerconfig"
	"github.com/agentydragon/ducktape/agentplane/testing/postgres"
	"google.golang.org/protobuf/proto"
)

func NewWithDSN(t testing.TB, database *postgres.Database) (*sessionstore.Store, string) {
	t.Helper()
	dsn := database.Clone(t)
	return sessionstore.New(postgres.Open(t, dsn), 30*time.Second, Settings()), dsn
}

// Settings gives a test Store a deployment's required limits.
func Settings() *samplersettings.Settings {
	return &samplersettings.Settings{Settings: testsupport.WithRequiredLimits(&samplerconfig.Settings{})}
}

func New(t testing.TB, database *postgres.Database) *sessionstore.Store {
	t.Helper()
	store, _ := NewWithDSN(t, database)
	return store
}

func AttemptPolicy() *sessionstore.ProviderAttemptPolicy {
	return &sessionstore.ProviderAttemptPolicy{Budget: 3, Lease: time.Minute}
}

func CreateSession(t *testing.T, store *sessionstore.Store, request *sessionconfig.Configuration, serviceSPIFFEID string, api protocol.APIStyle) (*sessionstore.Session, error) {
	t.Helper()
	testsupport.FillSessionConfigurationDefaults(request)
	platformInstructions := testsupport.PlatformInstructions
	return store.CreateSession(t.Context(), request, serviceSPIFFEID, api, &platformInstructions)
}

func OpenSession(t *testing.T, store *sessionstore.Store) *sessionstore.Session {
	t.Helper()
	request := testsupport.SessionConfig("")
	session, err := CreateSession(t, store, request, peertls.SessionsURI, protocol.APIStyleResponses)
	if err != nil {
		t.Fatal(err)
	}
	return session
}

func ClaimedSession(t *testing.T, database *postgres.Database) (*sessionstore.Store, *sessionstore.Session, sessionstore.Owner) {
	t.Helper()
	store := New(t, database)
	session := OpenSession(t, store)
	owner, err := store.Claim(t.Context(), session.ConversationID, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	return store, session, owner
}

func ClaimedExecutorStore(t *testing.T, database *postgres.Database) (*sessionstore.Store, sessionstore.Owner) {
	t.Helper()
	store, _, owner := ClaimedSession(t, database)
	if err := store.SetExecutorSession(t.Context(), owner, "retained-executor", nil); err != nil {
		t.Fatal(err)
	}
	return store, owner
}

func AssertNoUnresolvedNestedIntents(t *testing.T, store *sessionstore.Store, owner sessionstore.Owner) {
	t.Helper()
	count := postgres.Count(t, store.DB(), "SELECT count(*) FROM sampler_intent WHERE conversation_id=$1 AND result_json IS NULL AND result_proto IS NULL", owner.ConversationID)
	if count != 0 {
		t.Fatalf("unresolved nested intents=%d", count)
	}
}

// ExecutorIntent is a stored executor intent. Result is nil while the intent is unresolved.
type ExecutorIntent struct {
	ID      string
	Request *executorintent.Request
	Result  *executorintent.Result
}

// ExecutorIntents returns a conversation's executor intents, in no particular order.
func ExecutorIntents(t *testing.T, store *sessionstore.Store, conversationID string) []ExecutorIntent {
	t.Helper()
	var intents []ExecutorIntent
	postgres.Scan(t, store.DB(), func(rows *sql.Rows) error {
		var requestWire, resultWire []byte
		intent := ExecutorIntent{Request: &executorintent.Request{}}
		if err := rows.Scan(&intent.ID, &requestWire, &resultWire); err != nil {
			return err
		}
		if err := proto.Unmarshal(requestWire, intent.Request); err != nil {
			return err
		}
		if resultWire != nil {
			intent.Result = &executorintent.Result{}
			if err := proto.Unmarshal(resultWire, intent.Result); err != nil {
				return err
			}
		}
		intents = append(intents, intent)
		return nil
	}, "SELECT id::text, request_proto, result_proto FROM sampler_intent WHERE conversation_id=$1 AND effect_kind='executor'", conversationID)
	return intents
}

// ToolIntent is a stored tool intent. Result is nil while the intent is unresolved.
type ToolIntent struct {
	ID      string
	Request *intentrecord.ToolRequest
	Result  *intentrecord.ToolResult
}

// ToolIntents returns a conversation's tool intents, in no particular order.
func ToolIntents(t *testing.T, store *sessionstore.Store, conversationID string) []ToolIntent {
	t.Helper()
	var intents []ToolIntent
	postgres.Scan(t, store.DB(), func(rows *sql.Rows) error {
		var requestWire, resultWire []byte
		intent := ToolIntent{Request: &intentrecord.ToolRequest{}}
		if err := rows.Scan(&intent.ID, &requestWire, &resultWire); err != nil {
			return err
		}
		if err := proto.Unmarshal(requestWire, intent.Request); err != nil {
			return err
		}
		if resultWire != nil {
			intent.Result = &intentrecord.ToolResult{}
			if err := proto.Unmarshal(resultWire, intent.Result); err != nil {
				return err
			}
		}
		intents = append(intents, intent)
		return nil
	}, "SELECT id::text, request_proto, result_proto FROM sampler_intent WHERE conversation_id=$1 AND effect_kind='tool'", conversationID)
	return intents
}

// CellIntent is a stored cell intent. Result is nil while the intent is unresolved.
type CellIntent struct {
	Request *intentrecord.CellRequest
	Result  *intentrecord.CellResult
}

// CellIntents returns a conversation's cell intents, in no particular order.
func CellIntents(t *testing.T, store *sessionstore.Store, conversationID string) []CellIntent {
	t.Helper()
	var intents []CellIntent
	postgres.Scan(t, store.DB(), func(rows *sql.Rows) error {
		var requestWire, resultWire []byte
		if err := rows.Scan(&requestWire, &resultWire); err != nil {
			return err
		}
		intent := CellIntent{Request: &intentrecord.CellRequest{}}
		if err := proto.Unmarshal(requestWire, intent.Request); err != nil {
			return err
		}
		if resultWire != nil {
			intent.Result = &intentrecord.CellResult{}
			if err := proto.Unmarshal(resultWire, intent.Result); err != nil {
				return err
			}
		}
		intents = append(intents, intent)
		return nil
	}, "SELECT request_proto, result_proto FROM sampler_intent WHERE conversation_id=$1 AND effect_kind='cell'", conversationID)
	return intents
}

// CellResult returns the result of a conversation's only cell intent; nil while it is unresolved.
func CellResult(t *testing.T, store *sessionstore.Store, conversationID string) *intentrecord.CellResult {
	t.Helper()
	intents := CellIntents(t, store, conversationID)
	if len(intents) != 1 {
		t.Fatalf("cell intents=%d, want 1", len(intents))
	}
	return intents[0].Result
}

// MatchingExecutorIntents returns a conversation's executor intents whose requests match.
func MatchingExecutorIntents(t *testing.T, store *sessionstore.Store, conversationID string, match func(*executorintent.Request) bool) []ExecutorIntent {
	t.Helper()
	var matched []ExecutorIntent
	for _, intent := range ExecutorIntents(t, store, conversationID) {
		if match(intent.Request) {
			matched = append(matched, intent)
		}
	}
	return matched
}

// OneExecutorIntent is a conversation's only executor intent whose request matches.
func OneExecutorIntent(t *testing.T, store *sessionstore.Store, conversationID string, match func(*executorintent.Request) bool) ExecutorIntent {
	t.Helper()
	matched := MatchingExecutorIntents(t, store, conversationID, match)
	if len(matched) != 1 {
		t.Fatalf("matching executor intents=%d, want 1: %v", len(matched), matched)
	}
	return matched[0]
}

func AdmitInput(t *testing.T, store *sessionstore.Store, sessionID, commandID, text string) {
	t.Helper()
	if _, err := store.Admit(t.Context(), sessionID, &commandpb.Command{CommandId: commandID, Operation: &commandpb.Command_SubmitInput{SubmitInput: &commandpb.SubmitInput{Text: text}}}, peertls.SessionsURI, nil); err != nil {
		t.Fatal(err)
	}
}

func AppendModelToolCall(t *testing.T, store *sessionstore.Store, owner sessionstore.Owner, call protocol.ToolInvocation) {
	t.Helper()
	intentID, _, err := store.Begin(t.Context(), owner, sessionstore.IntentPayload{Kind: sessionstore.PendingIntentSampling}, nil, AttemptPolicy())
	if err != nil {
		t.Fatal(err)
	}
	itemType := responses.ItemFunctionCall
	if call.Encoding == protocol.ExecEncodingFreeform {
		itemType = responses.ItemCustomToolCall
	}
	item := responses.Item{Type: itemType, CallID: call.CallID, Name: call.Name}
	if call.Encoding == protocol.ExecEncodingJSON {
		item.Arguments = call.Input
	} else {
		item.Input = call.Input
	}
	if err := store.Finish(t.Context(), owner, intentID, testsupport.ResponsesResult(), testsupport.NativeResponsesRecords(t, item), nil); err != nil {
		t.Fatal(err)
	}
}
