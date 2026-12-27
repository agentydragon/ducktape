// Package inboxaccess enforces the `session_inbox_access` rules of PolicySets: which Sandboxes' Session inboxes a
// ServiceAccount or Identity may send messages to, by the PolicyBindings that grant it those rules.
package inboxaccess

import (
	"errors"
	"fmt"
	"slices"

	resourcepb "github.com/agentydragon/ducktape/agentplane/policy/api/resourcev1"
	"github.com/agentydragon/ducktape/agentplane/policy/client/reader"
	"github.com/agentydragon/ducktape/agentplane/policy/client/resolution"
)

const (
	ruleType = "session_inbox_access"
	// sendMessage is the one operation a rule can allow so far.
	sendMessage = "send_message"
)

// Rule is a `session_inbox_access` rule that allows `send_message` to its targets.
type Rule struct{ Targets *resourcepb.SandboxTargets }

// ParseRule reads a rule, refusing one this service cannot enforce as written.
func ParseRule(rule *resourcepb.Rule) (Rule, error) {
	if len(rule.Operations) == 0 {
		return Rule{}, errors.New("operations is required")
	}
	for _, operation := range rule.Operations {
		if operation != sendMessage {
			return Rule{}, fmt.Errorf("operation %q is not one this service enforces", operation)
		}
	}
	if rule.Targets == nil || (len(rule.Targets.Sandboxes) == 0 && len(rule.Targets.InboxTags) == 0 && !rule.Targets.AllSandboxes) {
		return Rule{}, errors.New("targets must name a Sandbox or an inbox tag, or set allSandboxes")
	}
	for _, target := range rule.Targets.Sandboxes {
		if !resolution.EnvironmentTargetPinned(target) {
			return Rule{}, errors.New("Sandbox target requires a UID")
		}
	}
	return Rule{Targets: rule.Targets}, nil
}

// Recipient is what a rule's targets match: the exact Sandbox and the inbox tags it holds now.
type Recipient struct {
	Name      string
	UID       string
	InboxTags []string
}

// covers reports whether the rule targets the recipient as it is now: every Sandbox, this one by name with no UID
// or with its UID, or an inbox tag it holds.
func (r Rule) covers(recipient Recipient) bool {
	if r.Targets.AllSandboxes {
		return true
	}
	for _, target := range r.Targets.Sandboxes {
		if resolution.EnvironmentTargetMatches(target, recipient.Name, recipient.UID) {
			return true
		}
	}
	return slices.ContainsFunc(r.Targets.InboxTags, func(tag string) bool { return slices.Contains(recipient.InboxTags, tag) })
}

// Permits reports whether a binding of the sender grants a rule allowing a send to the recipient.
// The caller checks the index's availability before consulting it.
func Permits(rules *reader.Index[Rule], sender reader.Subject, recipient Recipient) bool {
	for _, grant := range rules.Grants(sender) {
		for _, set := range grant.Sets {
			for _, rule := range set.Rules {
				if rule.Rule.covers(recipient) {
					return true
				}
			}
		}
	}
	return false
}

// NewRules returns an empty index of send rules, for a caller that watches them itself.
func NewRules() *reader.Index[Rule] { return reader.NewIndex(ruleType, ParseRule) }
