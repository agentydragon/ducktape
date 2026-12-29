// Package inboxaccess enforces the `session_inbox_access` rules of PolicySets: which Environments' Session inboxes a
// ServiceAccount or Identity may send messages to, by the PolicyBindings that grant it those rules.
package inboxaccess

import (
	"errors"
	"slices"

	resourcepb "github.com/agentydragon/ducktape/agentplane/policy/api/resourcev1"
	"github.com/agentydragon/ducktape/agentplane/policy/client/reader"
	"github.com/agentydragon/ducktape/agentplane/policy/client/resolution"
)

// Rule is a `session_inbox_access` rule that allows `send_message` to its targets.
type Rule struct {
	Targets *resourcepb.EnvironmentTargets
}

// ParseRule reads a rule, refusing one this service cannot enforce as written.
func ParseRule(g *resourcepb.Grant) (Rule, error) {
	targets := g.GetSendMessage()
	if targets == nil || (len(targets.Environments) == 0 && len(targets.InboxTags) == 0 && !targets.AllEnvironments) {
		return Rule{}, errors.New("targets must name an Environment or an inbox tag, or set allSandboxes")
	}
	for _, target := range targets.Environments {
		if !resolution.EnvironmentTargetPinned(target) {
			return Rule{}, errors.New("Environment target requires a UID")
		}
	}
	return Rule{Targets: targets}, nil
}

// Recipient is what a rule's targets match: the exact Environment and the inbox tags it holds now.
type Recipient struct {
	Name      string
	UID       string
	InboxTags []string
}

// covers reports whether the rule targets the recipient as it is now: every Environment, this one by name with no UID
// or with its UID, or an inbox tag it holds.
func (r Rule) covers(recipient Recipient) bool {
	if r.Targets.AllEnvironments {
		return true
	}
	for _, target := range r.Targets.Environments {
		if resolution.EnvironmentTargetMatches(target, recipient.UID) {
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
func NewRules() *reader.Index[Rule] {
	return reader.NewIndex(func(g *resourcepb.Grant) bool { return g.GetSendMessage() != nil }, ParseRule)
}
