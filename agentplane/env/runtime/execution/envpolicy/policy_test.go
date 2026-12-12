package envpolicy

import (
	"strings"
	"testing"
)

func TestEnvironmentPolicyAndRestrictedVariables(t *testing.T) {
	t.Setenv("NATIVE_TEST_SECRET", "hide")
	t.Setenv("NATIVE_TEST_VISIBLE", "show")
	env, err := (&Policy{Inherit: "all", Set: map[string]string{"NATIVE_TEST_ADDED": "yes"}, IncludeOnly: []string{"NATIVE_TEST_*"}}).Build(map[string]string{"NODE_REPL_AUTH_TOKEN": "not allowed"})
	if err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(env, "\n")
	if strings.Contains(joined, "NATIVE_TEST_SECRET") || strings.Contains(joined, "NODE_REPL_AUTH_TOKEN") || !strings.Contains(joined, "NATIVE_TEST_VISIBLE=show") || !strings.Contains(joined, "NATIVE_TEST_ADDED=yes") {
		t.Fatal(joined)
	}
}
