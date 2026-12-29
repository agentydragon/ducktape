// Package routerule parses LLM route grants without depending on the policy reader.
package routerule

import (
	"fmt"
	"strings"
	"unicode"

	resourcepb "github.com/agentydragon/ducktape/agentplane/policy/api/resourcev1"
	"k8s.io/apimachinery/pkg/util/sets"
)

// maxNames and maxNameBytes match the Crossplane schema's limits.
const (
	maxNames     = 256
	maxNameBytes = 256
)

func Matches(g *resourcepb.Grant) bool { return g.GetLlmRoute() != nil }

// Rule is the set of exact route IDs one grant names.
type Rule struct {
	Names sets.Set[string]
}

// ParseRule reads an LLM route grant: 1 to 256 distinct route IDs of 1 to 256 bytes, none holding
// whitespace or control characters. A name is matched exactly, so a malformed one could never match.
func ParseRule(g *resourcepb.Grant) (Rule, error) {
	names := g.GetLlmRoute().GetNames()
	if len(names) == 0 || len(names) > maxNames {
		return Rule{}, fmt.Errorf("an LLM route grant names 1 to %d routes", maxNames)
	}
	rule := Rule{Names: sets.New[string]()}
	for _, name := range names {
		if name == "" || len(name) > maxNameBytes || strings.ContainsFunc(name, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }) {
			return Rule{}, fmt.Errorf("route %q must be 1 to %d bytes without whitespace", name, maxNameBytes)
		}
		if rule.Names.Has(name) {
			return Rule{}, fmt.Errorf("route %q is named twice", name)
		}
		rule.Names.Insert(name)
	}
	return rule, nil
}
