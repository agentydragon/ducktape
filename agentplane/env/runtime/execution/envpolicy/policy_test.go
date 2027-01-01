package envpolicy

import (
	"slices"
	"testing"

	"github.com/agentydragon/ducktape/agentplane/env/envconfig"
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
	got, err := p.Build(map[string]string{"NATIVE_TEST_ADDED": "override", "OTHER": "a=b"}, testRules())
	want := []string{"NATIVE_TEST_ADDED=override", "NATIVE_TEST_Secret_Key_Token=show", "NATIVE_TEST_VISIBLE=show", "NATIVE_TEST_X12=show", "NATIVE_TEST_[1]=literal", "OTHER=a=b"}
	if err != nil || !slices.Equal(got, want) {
		t.Fatalf("got %q, %v, want %q", got, err, want)
	}
}

func testRules() *envconfig.NativeEnvironmentPolicy {
	return &envconfig.NativeEnvironmentPolicy{
		Core:       &envconfig.NativeEnvironmentPolicy_Names{Names: []string{"test_allowed", "test_inherited"}},
		Restricted: &envconfig.NativeEnvironmentPolicy_Names{Names: []string{"test_inherited", "test_set", "test_explicit"}},
	}
}

func TestRestrictionsApplyToAllSources(t *testing.T) {
	t.Setenv("TEST_INHERITED", "hidden")
	t.Setenv("TEST_ALLOWED", "allowed")
	t.Setenv("TEST_NOT_CORE", "unused")
	p := Policy{Inherit: "core", IgnoreDefaultExcludes: true, Set: map[string]string{"TEST_SET": "hidden"}}
	got, err := p.Build(map[string]string{"TEST_EXPLICIT": "hidden"}, testRules())
	if err != nil || !slices.Equal(got, []string{"TEST_ALLOWED=allowed"}) {
		t.Fatalf("unexpected environment %q, err=%v", got, err)
	}
}

func TestAbsentPolicy(t *testing.T) {
	var p *Policy
	rules := testRules()
	explicit := map[string]string{"TEST_EXPLICIT": "test"}
	got, err := p.Build(explicit, rules)
	if err != nil || got == nil || len(got) != 0 {
		t.Fatalf("expected an explicit empty environment, got %q, %v", got, err)
	}
	rules.Restricted.Names = nil
	got, err = p.Build(explicit, rules)
	if err != nil || !slices.Equal(got, []string{"TEST_EXPLICIT=test"}) {
		t.Fatalf("empty restriction list: %q, %v", got, err)
	}
}
