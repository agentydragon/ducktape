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
	byUID     map[string]policyapi.SetReference
	byName    map[string]policyapi.SetReference
	sets      map[policyapi.SetReference]PolicySet[R]
	refused   map[policyapi.SetReference]Refusal
}

func New[R any](ruleType string, parse func(policyapi.Rule) (R, error), extraTypes ...string) *Catalog[R] {
	return &Catalog[R]{
		ruleTypes: append([]string{ruleType}, extraTypes...), parse: parse,
		byUID:   map[string]policyapi.SetReference{},
		byName:  map[string]policyapi.SetReference{},
		sets:    map[policyapi.SetReference]PolicySet[R]{},
		refused: map[policyapi.SetReference]Refusal{},
	}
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
	ref := policyapi.SetReference{Name: set.Name, UID: set.UID}
	c.byName[set.Name] = ref
	if set.UID != "" {
		c.byUID[set.UID] = ref
	}
	if parsed.err != nil {
		c.refused[ref] = Refusal{Set: set.Name, UID: set.UID, Generation: set.Generation, Reason: parsed.err.Error()}
		return parsed.err
	}
	c.sets[ref] = set
	return nil
}

func (c *Catalog[R]) Delete(name string) {
	ref := c.byName[name]
	delete(c.byUID, ref.UID)
	delete(c.sets, ref)
	delete(c.refused, ref)
	delete(c.byName, name)
}

// Get returns a set only when it exists and parses.
func (c *Catalog[R]) Get(name string) (PolicySet[R], bool) {
	set, ok := c.sets[c.byName[name]]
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

// Resolve inspects the current catalog by name without evaluating a binding.
func (c *Catalog[R]) Resolve(names []string) Resolution[R] {
	var result Resolution[R]
	for _, name := range names {
		ref, ok := c.byName[name]
		if !ok {
			result.Missing = append(result.Missing, name)
			continue
		}
		c.classify(ref, &result)
	}
	return result
}

// ResolvePinned performs exact lookups. It never consults the name index.
func (c *Catalog[R]) ResolvePinned(refs []policyapi.SetReference) Resolution[R] {
	var result Resolution[R]
	for _, ref := range refs {
		if ref.Name == "" {
			pin, ok := c.byUID[ref.UID]
			if !ok || ref.UID == policyapi.UnresolvedCredentialUID {
				result.Missing = append(result.Missing, ref.UID)
				continue
			}
			ref = pin
		}
		if ref.UID == "" || ref.UID == policyapi.UnresolvedCredentialUID {
			result.Missing = append(result.Missing, ref.Name)
			continue
		}
		c.classify(ref, &result)
	}
	return result
}

func (c *Catalog[R]) classify(ref policyapi.SetReference, result *Resolution[R]) {
	if set, ok := c.sets[ref]; ok {
		result.Sets = append(result.Sets, set)
	} else if refusal, ok := c.refused[ref]; ok {
		result.Refused = append(result.Refused, refusal)
	} else {
		result.Missing = append(result.Missing, ref.Name)
	}
}
