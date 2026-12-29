package catalog

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/action_service/internal/argumentschema"
)

// testPatternBudget keeps catastrophic-pattern cases short.
const testPatternBudget = 250 * time.Millisecond

func TestPatternFailureSurvivesArgumentChecking(t *testing.T) {
	const schema = `{"type":"object","properties":{"value":{"not":{"pattern":"^(?=a)(a+)+$"}}}}`
	validation, compiled := inspectSchema(json.RawMessage(schema), testPatternBudget)
	if compiled == nil {
		t.Fatal("schema failed to compile")
	}
	definition := ActionDefinition{InputSchemaValidation: validation, Arguments: compiled}
	value := map[string]any{"value": strings.Repeat("a", 96) + "!"}
	if err := definition.CheckArguments(t.Context(), value); !errors.Is(err, argumentschema.ErrPatternEvaluation) {
		t.Fatalf("CheckArguments returned %v; want pattern failure", err)
	}
	wire, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	var decoded map[string]any
	if err := DecodeArguments(t.Context(), compiled, wire, &decoded); !errors.Is(err, argumentschema.ErrPatternEvaluation) {
		t.Fatalf("DecodeArguments returned %v; want pattern failure", err)
	}
}
