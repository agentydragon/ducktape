// Package resolution parses one reader's rules and resolves the sets referenced by a binding.
package resolution

import (
	"fmt"
	"slices"

	"github.com/agentydragon/ducktape/agentplane/policy/api/policypb"
	resourcepb "github.com/agentydragon/ducktape/agentplane/policy/api/resourcev1"
	"github.com/agentydragon/ducktape/agentplane/policy/grants"
)

// NumberedRule is one of a set's rules of the reader's type, numbered by its position among all of
// the set's rules, so a rule keeps its number whatever other readers' rules sit beside it.
type NumberedRule[R any] struct {
	Number int
	Rule   R
}

// PolicySet is a set as one reader sees it: only the rules of its type.
type PolicySet[R any] struct {
	Name       string
	UID        string
	Generation int64
	Rules      []NumberedRule[R]
}

// Catalog caches parsed sets for one rule type. The owner synchronizes access.
type Catalog[R any] struct {
	ruleTypes []string
	parse     func(*resourcepb.Rule) (R, error)
	byUID     map[string]*ParsedSet[R]
	byName    map[string]*ParsedSet[R]
}

func New[R any](ruleType string, parse func(*resourcepb.Rule) (R, error), extraTypes ...string) *Catalog[R] {
	return &Catalog[R]{
		ruleTypes: append([]string{ruleType}, extraTypes...), parse: parse,
		byUID: make(map[string]*ParsedSet[R]), byName: make(map[string]*ParsedSet[R]),
	}
}

// ParsedSet holds a parsed set or the error that prevents it from contributing rules.
type ParsedSet[R any] struct {
	set PolicySet[R]
	err error
}

// Parse examines rules of this catalog's type. It does not mutate the catalog.
func (c *Catalog[R]) Parse(set *policypb.PolicySet) ParsedSet[R] {
	parsed := PolicySet[R]{Name: set.GetIdentity().GetName(), UID: set.GetIdentity().GetUid(), Generation: set.GetGeneration()}
	spec, err := grants.Legacy(set.GetSpec())
	if err != nil {
		return ParsedSet[R]{set: parsed, err: err}
	}
	for number, raw := range spec.GetRules() {
		if !slices.Contains(c.ruleTypes, raw.GetType()) {
			continue
		}
		rule, err := c.parse(raw)
		if err != nil {
			parsed.Rules = nil
			return ParsedSet[R]{set: parsed, err: fmt.Errorf("rules[%d]: %w", number, err)}
		}
		parsed.Rules = append(parsed.Rules, NumberedRule[R]{Number: number, Rule: rule})
	}
	return ParsedSet[R]{set: parsed}
}

// Replace stores a parse result and returns any refusal.
func (c *Catalog[R]) Replace(parsed ParsedSet[R]) error {
	set := parsed.set
	c.Delete(set.Name)
	c.byName[set.Name] = &parsed
	if set.UID != "" && set.UID != UnresolvedCredentialUID {
		c.byUID[set.UID] = &parsed
	}
	return parsed.err
}

func (c *Catalog[R]) Delete(name string) {
	if parsed := c.byName[name]; parsed != nil {
		delete(c.byUID, parsed.set.UID)
		delete(c.byName, name)
	}
}

// Get returns a set only when it exists and parses.
func (c *Catalog[R]) Get(name string) (PolicySet[R], bool) {
	if parsed := c.byName[name]; parsed != nil && parsed.err == nil {
		return parsed.set, true
	}
	return PolicySet[R]{}, false
}

// Refusal is a set with a rule of this type that does not parse, and why.
type Refusal struct {
	Set        string
	UID        string
	Generation int64
	Reason     string
}

// Resolution is how the sets a binding names stand for this reader, each list in the order named. A
// missing or refused set takes nothing from the others.
type Resolution[R any] struct {
	// Sets are the named sets that parse, those with no rules of this type included.
	Sets    []PolicySet[R]
	Missing []string
	Refused []Refusal
}

// Rules is how many rules of this type the sets that parse hold.
func (r Resolution[R]) Rules() int {
	rules := 0
	for _, set := range r.Sets {
		rules += len(set.Rules)
	}
	return rules
}

// Resolve inspects the current catalog by name without evaluating a binding.
func (c *Catalog[R]) Resolve(names []string) Resolution[R] {
	var result Resolution[R]
	for _, name := range names {
		ref, ok := c.byName[name]
		if !ok {
			result.Missing = append(result.Missing, name)
			continue
		}
		result.add(ref)
	}
	return result
}

// ResolvePinned uses only the UID index. Named references are invalid in storage.
func (c *Catalog[R]) ResolvePinned(refs []*resourcepb.SetReference) Resolution[R] {
	var result Resolution[R]
	for _, ref := range refs {
		parsed := c.byUID[ref.GetUid()]
		if parsed == nil || ref.GetName() != "" {
			label := ref.GetUid()
			if ref.GetName() != "" {
				label = ref.GetName()
			}
			result.Missing = append(result.Missing, label)
			continue
		}
		result.add(parsed)
	}
	return result
}

func (r *Resolution[R]) add(parsed *ParsedSet[R]) {
	set := parsed.set
	if parsed.err != nil {
		r.Refused = append(r.Refused, Refusal{Set: set.Name, UID: set.UID, Generation: set.Generation, Reason: parsed.err.Error()})
		return
	}
	r.Sets = append(r.Sets, set)
}
