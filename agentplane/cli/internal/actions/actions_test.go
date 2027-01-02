package actions

import "testing"

func TestActionStateFilterRequiresFullEnumName(t *testing.T) {
	for _, name := range []string{"succeeded", "action_state_succeeded", "ACTION_STATE_UNSPECIFIED", "ACTION_STATE_NOT_A_STATE"} {
		if _, err := actionState(name); err == nil {
			t.Errorf("accepted --state %q", name)
		}
	}
}
