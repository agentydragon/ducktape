package routerule

import (
	"fmt"
	"strings"
	"testing"

	resourcepb "github.com/agentydragon/ducktape/agentplane/policy/api/resourcev1"
)

func grant(names ...string) *resourcepb.Grant {
	return &resourcepb.Grant{Permission: &resourcepb.Grant_LlmRoute{LlmRoute: &resourcepb.LlmRouteAccess{Names: names}}}
}

func TestParseRuleReadsExactNames(t *testing.T) {
	rule, err := ParseRule(grant("test-provider/test-shape/test-route-a", "test-provider/test-shape/test-route-b"))
	if err != nil || !rule.Names.Has("test-provider/test-shape/test-route-b") || rule.Names.Has("test-provider/test-shape/test-route") {
		t.Fatalf("ParseRule = %v, %v", rule.Names, err)
	}
}

func TestParseRuleRefusesMalformedGrants(t *testing.T) {
	many := make([]string, maxNames+1)
	for i := range many {
		many[i] = fmt.Sprintf("test-route-%d", i)
	}
	for name, g := range map[string]*resourcepb.Grant{
		"no names":   grant(),
		"empty name": grant(""),
		"whitespace": grant("test-route a"),
		"control":    grant("test-route\x00"),
		"too long":   grant(strings.Repeat("m", maxNameBytes+1)),
		"duplicate":  grant("test-route", "test-route"),
		"too many":   grant(many...),
	} {
		if _, err := ParseRule(g); err == nil {
			t.Errorf("%s: ParseRule accepted %v", name, g)
		}
	}
}
