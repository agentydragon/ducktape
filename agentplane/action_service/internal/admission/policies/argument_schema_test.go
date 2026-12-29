package policies

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/action_service/internal/argumentschema"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/store"
	"github.com/agentydragon/ducktape/agentplane/policy/client/reader"
	"github.com/santhosh-tekuri/jsonschema/v6"
	"k8s.io/apimachinery/pkg/util/sets"
)

func TestPatternTimeoutDoesNotAutoApprove(t *testing.T) {
	// The `not` would turn a timeout treated as a plain mismatch into a match.
	document, err := jsonschema.UnmarshalJSON(strings.NewReader(`{"properties":{"value":{"not":{"pattern":"^(?=a)(a+)+$"}}}}`))
	if err != nil {
		t.Fatal(err)
	}
	schema, err := argumentschema.Compile(document, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	policy := ArgumentSchema{compiled: schema}
	action := store.ActionIdentity{Group: "test-group", Name: "test-action"}
	if outcome := policy.evaluate(context.Background(), action, map[string]any{"value": strings.Repeat("a", 96) + "!"}, nil); outcome == nil {
		t.Fatal("policy returned nil")
	} else if _, ok := outcome.(Indeterminate); !ok {
		t.Fatalf("timed-out policy must go to human path, got %T", outcome)
	}
	if outcome := policy.evaluate(context.Background(), action, map[string]any{"value": "safe"}, nil); outcome == nil {
		t.Fatal("policy returned nil")
	} else if _, ok := outcome.(Matched); !ok {
		t.Fatalf("normal policy should match, got %T", outcome)
	}
}

// Even an independent later auto-approval must not hide an earlier schema evaluation failure.
func TestPatternTimeoutStopsLaterAutoApproval(t *testing.T) {
	document, err := jsonschema.UnmarshalJSON(strings.NewReader(`{"properties":{"value":{"not":{"pattern":"^(?=a)(a+)+$"}}}}`))
	if err != nil {
		t.Fatal(err)
	}
	schema, err := argumentschema.Compile(document, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	action := store.ActionIdentity{Group: "test-group", Name: "test-action"}
	listed := map[string]sets.Set[string]{action.Group: sets.New(action.Name)}
	bindings := []Binding{{PolicySets: []PolicySet{{Policies: []reader.NumberedRule[Policy]{
		{Number: 0, Rule: Policy{Actions: listed, Kind: ArgumentSchema{compiled: schema}}},
		{Number: 1, Rule: Policy{Actions: listed, Kind: ExactActions{}}},
	}}}}}
	provider := NewProvider(nil)
	slow := map[string]any{"value": strings.Repeat("a", 96) + "!"}
	if got := provider.Decide(t.Context(), bindings, action, nil, slow); got == nil {
		t.Fatal("provider returned nil")
	} else if _, ok := got.(NoOpinion); !ok {
		t.Fatalf("failed evaluation fell through to approval: %T", got)
	}
	// A true mismatch still lets the later independent rule approve.
	if got := provider.Decide(t.Context(), bindings, action, nil, map[string]any{"value": "aaaa"}); got == nil {
		t.Fatal("provider returned nil")
	} else if _, ok := got.(Allow); !ok {
		t.Fatalf("normal mismatch did not allow later rule: %T", got)
	}
}

func TestProviderMatchesOnlyTheExactActionName(t *testing.T) {
	for _, tc := range []struct {
		name, requestName, listedName string
		wantAllow                     bool
	}{
		{"exact RPC name", "ReadMailbox", "ReadMailbox", true},
		{"legacy request name", "read_mailbox", "ReadMailbox", false},
		{"legacy policy name", "ReadMailbox", "read_mailbox", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			action := store.ActionIdentity{Group: "sessions", Name: tc.requestName}
			policy := Policy{
				Actions: map[string]sets.Set[string]{action.Group: sets.New(tc.listedName)},
				Kind:    ExactActions{},
			}
			bindings := []Binding{{PolicySets: []PolicySet{{Policies: []reader.NumberedRule[Policy]{{Number: 0, Rule: policy}}}}}}
			decision := NewProvider(nil).Decide(t.Context(), bindings, action, nil, nil)
			_, allowed := decision.(Allow)
			if allowed != tc.wantAllow {
				t.Fatalf("policy for %q against request %q = %#v; allowed = %t", tc.listedName, tc.requestName, decision, allowed)
			}
		})
	}
}
