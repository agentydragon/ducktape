package envpolicy

import (
	"slices"
	"testing"
)

func TestFilterOrder(t *testing.T) {
	t.Setenv("NATIVE_TEST_Secret_Key_Token", "show")
	t.Setenv("NATIVE_TEST_VISIBLE", "show")
	t.Setenv("NATIVE_TEST_X1", "hide")
	t.Setenv("NATIVE_TEST_X12", "show")
	p := Policy{
		Inherit: "all", IgnoreDefaultExcludes: true,
		Exclude:     []string{"native_test_x?", "NATIVE_TEST_ADDED"},
		Set:         map[string]string{"NATIVE_TEST_ADDED": "yes", "OUTSIDE": "hide", "NATIVE_TEST_[1]": "literal", "NATIVE_TEST_1": "hide"},
		IncludeOnly: []string{"native_test_[1]", "native_test_visible", "native_test_X*", "native_test_added", "native_test_secret_key_token"},
	}
	got, err := p.Build(map[string]string{"NATIVE_TEST_ADDED": "override", "OTHER": "a=b"})
	want := []string{"NATIVE_TEST_ADDED=override", "NATIVE_TEST_Secret_Key_Token=show", "NATIVE_TEST_VISIBLE=show", "NATIVE_TEST_X12=show", "NATIVE_TEST_[1]=literal", "OTHER=a=b"}
	if err != nil || !slices.Equal(got, want) {
		t.Fatalf("got %q, %v, want %q", got, err, want)
	}
}

func TestRestrictionsApplyToAllSources(t *testing.T) {
	t.Setenv("OPENAI_IDENTITY_TOKEN_FILE", "hidden")
	t.Setenv("NATIVE_TEST_TOKEN", "allowed")
	p := Policy{Inherit: "all", IgnoreDefaultExcludes: true, Set: map[string]string{"openai_federation_rule_id": "hidden"}, IncludeOnly: []string{"OPENAI_IDENTITY_TOKEN_FILE", "OPENAI_FEDERATION_RULE_ID", "NATIVE_TEST_TOKEN"}}
	got, err := p.Build(map[string]string{"NoDe_RePl_AuTh_ToKeN": "hidden", "OPENAI_WORKLOAD_IDENTITY_CONTEXT": "hidden", "CODEX_EXEC_SERVER_NOISE_AUTH_TOKEN": "hidden", "CODEX_GUARDIAN_DECISIONS_API_KEY": "hidden"})
	if err != nil || !slices.Equal(got, []string{"NATIVE_TEST_TOKEN=allowed"}) {
		t.Fatalf("unexpected environment (%d entries), err=%v", len(got), err)
	}
}

func TestAbsentPolicy(t *testing.T) {
	var p *Policy
	got, err := p.Build(map[string]string{"node_repl_auth_token": "hidden"})
	if err != nil || got == nil || len(got) != 0 {
		t.Fatalf("expected an explicit empty environment, got %q, %v", got, err)
	}
}
