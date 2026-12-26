package reader

import (
	"strings"
	"testing"

	"github.com/agentydragon/ducktape/agentplane/policy/client/resolution"
)

func TestTheConditionNamesWhatIsUnavailable(t *testing.T) {
	if missing := judge(testCondition, Resolution[[]string]{}); missing.Status != conditionFalse || missing.Reason != resolution.PolicySetUnavailable {
		t.Errorf("a binding without references: %+v", missing)
	}
	refused := judge(testCondition, Resolution[[]string]{
		Sets:    []PolicySet[[]string]{{Name: "test-early"}},
		Missing: []string{"test-late"}, Refused: []Refusal{{Set: "test-broken", Reason: "test reason"}},
	})
	if refused.Type != testCondition.Type || refused.Status != conditionFalse || refused.Reason != resolution.PolicySetUnavailable ||
		!strings.Contains(refused.Message, "test-late") || !strings.Contains(refused.Message, "test-broken") {
		t.Errorf("a binding with a missing and a refused set: %+v", refused)
	}
	if ready := judge(testCondition, Resolution[[]string]{Sets: []PolicySet[[]string]{{Name: "test-early"}}}); ready.Type != testCondition.Type ||
		ready.Status != conditionTrue || ready.Reason != testCondition.Reason {
		t.Errorf("a binding whose sets all parse: %+v", ready)
	}
}
