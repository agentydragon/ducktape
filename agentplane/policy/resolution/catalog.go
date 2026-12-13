// Package resolution parses one reader's rules and resolves the sets referenced by a binding.
package resolution

import (
	"fmt"
	"slices"

	policyapi "github.com/agentydragon/ducktape/agentplane/policy/api/v1alpha1"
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
	parse     func(policyapi.Rule) (R, error)
	sets      map[string]PolicySet[R]
	refused   map[string]Refusal
}

func New[R any](ruleType string, parse func(policyapi.Rule) (R, error), extraTypes ...string) *Catalog[R] {
	return &Catalog[R]{ruleTypes: append([]string{ruleType}, extraTypes...), parse: parse, sets: map[string]PolicySet[R]{}, refused: map[string]Refusal{}}
}

// ParsedSet holds a parsed set or the error that prevents it from contributing rules.
type ParsedSet[R any] struct {
	set PolicySet[R]
	err error
}

// Parse examines rules of this catalog's type. It does not mutate the catalog.
func (c *Catalog[R]) Parse(set *policyapi.PolicySet) ParsedSet[R] {
	parsed := PolicySet[R]{Name: set.Name, UID: string(set.UID), Generation: set.Generation}
	for number, raw := range set.Spec.Rules {
		if !slices.Contains(c.ruleTypes, raw.Type) {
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
	if parsed.err != nil {
		c.refused[set.Name] = Refusal{Set: set.Name, UID: set.UID, Generation: set.Generation, Reason: parsed.err.Error()}
		return parsed.err
	}
	c.sets[set.Name] = set
	return nil
}

func (c *Catalog[R]) Delete(name string) {
	delete(c.sets, name)
	delete(c.refused, name)
}

// Get returns a set only when it exists and parses.
func (c *Catalog[R]) Get(name string) (PolicySet[R], bool) {
	set, ok := c.sets[name]
	return set, ok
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

// Resolve classifies each referenced set.
func (c *Catalog[R]) Resolve(names []string) Resolution[R] {
	return c.resolve(names, func(string, string) bool { return true })
}

// ResolvePinned treats missing pins and replaced targets as missing.
func (c *Catalog[R]) ResolvePinned(names []string, pins map[string]string) Resolution[R] {
	return c.resolve(names, func(name, uid string) bool { return policyapi.MatchesUID(pins[name], uid) })
}

func (c *Catalog[R]) resolve(names []string, matches func(string, string) bool) Resolution[R] {
	var resolution Resolution[R]
	for _, name := range names {
		if set, ok := c.Get(name); ok && matches(name, set.UID) {
			resolution.Sets = append(resolution.Sets, set)
		} else if refusal, ok := c.refused[name]; ok && matches(name, refusal.UID) {
			resolution.Refused = append(resolution.Refused, refusal)
		} else {
			resolution.Missing = append(resolution.Missing, name)
		}
	}
	return resolution
}
