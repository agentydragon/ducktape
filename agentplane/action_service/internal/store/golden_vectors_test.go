package store

import (
	_ "embed"
	"encoding/json"
	"testing"
)

// golden.json defines stored column forms, validation bounds and history cursors.
//
//go:embed golden.json
var goldenJSON []byte

// Valid records whether an input satisfies the store contract.
type vector struct {
	Name  string          `json:"name"`
	Input json.RawMessage `json:"input"`
	Valid bool            `json:"valid"`
}

// Stored holds the expected JSON representation of a valid input.
type storedVector struct {
	vector
	Stored json.RawMessage `json:"stored"`
}

// storedRequest is the columns of an `action_request` row that its submission fills.
type storedRequest struct {
	Action      json.RawMessage `json:"action"`
	Arguments   json.RawMessage `json:"arguments"`
	Title       string          `json:"title"`
	Description *string         `json:"description"`
}

type golden struct {
	Enums    map[string][]string `json:"enums"`
	Requests []struct {
		vector
		Stored storedRequest `json:"stored"`
	} `json:"requests"`
	DecisionInputs   []vector `json:"decision_inputs"`
	ProviderOutcomes []struct {
		vector
		// Decisive is whether the outcome decides; `no_opinion` defers to a human.
		Decisive bool `json:"decisive"`
	} `json:"provider_outcomes"`
	PolicyEvidence []storedVector `json:"policy_evidence"`
	HistoryCursors struct {
		Encoded []struct {
			Name      string `json:"name"`
			HistoryAt string `json:"history_at"`
			ID        string `json:"id"`
			Cursor    string `json:"cursor"`
		} `json:"encoded"`
		Decoded []struct {
			Name      string `json:"name"`
			Cursor    string `json:"cursor"`
			Valid     bool   `json:"valid"`
			HistoryAt string `json:"history_at"`
			ID        string `json:"id"`
		} `json:"decoded"`
	} `json:"history_cursors"`
	TerminalStates []struct {
		ExecutionState string `json:"execution_state"`
		ActionState    string `json:"action_state"`
	} `json:"terminal_states"`
	UnknownOutcomes []struct {
		Reason string          `json:"reason"`
		Error  json.RawMessage `json:"error"`
	} `json:"unknown_outcomes"`
}

// requestInput is the submission a vector holds.
func requestInput(t *testing.T, document json.RawMessage) ActionRequestInput {
	t.Helper()
	var wire struct {
		IdempotencyKey string `json:"idempotency_key"`
		Action         struct {
			Group string `json:"group"`
			Name  string `json:"name"`
		} `json:"action"`
		Arguments   json.RawMessage `json:"arguments"`
		Title       string          `json:"title"`
		Description *string         `json:"description"`
	}
	if err := json.Unmarshal(document, &wire); err != nil {
		t.Fatal(err)
	}
	return ActionRequestInput{
		IdempotencyKey: wire.IdempotencyKey,
		Action:         ActionIdentity{Group: wire.Action.Group, Name: wire.Action.Name},
		Arguments:      wire.Arguments,
		Title:          wire.Title,
		Description:    wire.Description,
	}
}

func loadGolden(t *testing.T) golden {
	t.Helper()
	var vectors golden
	if err := json.Unmarshal(goldenJSON, &vectors); err != nil {
		t.Fatal(err)
	}
	return vectors
}
