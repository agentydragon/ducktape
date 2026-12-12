// Package sessionaccess resolves permissions on Sessions by their recorded execution Identity.
// The caller remains the authenticated principal. No permission confers the target's credentials.
package sessionaccess

import (
	"errors"
	"fmt"

	policyapi "github.com/agentydragon/ducktape/agentplane/policy/api/v1alpha1"
	"github.com/agentydragon/ducktape/agentplane/policy/reader"
	"github.com/google/uuid"
)

const RuleType = "session_access"

type Permission uint8

const (
	Read Permission = 1 << iota
	Control
	Create
)

type Rule struct {
	target      reader.Identity
	permissions Permission
}

func ParseRule(r policyapi.Rule) (Rule, error) {
	target := r.TargetIdentity
	if r.Type != RuleType || target == nil || target.Name == "" || len(r.Operations) == 0 {
		return Rule{}, errors.New("session_access requires an exact target Identity and operations")
	}
	if err := uuid.Validate(string(target.UID)); err != nil {
		return Rule{}, fmt.Errorf("invalid target Identity UID: %w", err)
	}
	var permissions Permission
	for _, op := range r.Operations {
		var bit Permission
		switch op {
		case "read":
			bit = Read
		case "control":
			bit = Control
		case "create":
			bit = Create
		default:
			return Rule{}, fmt.Errorf("unknown session_access operation %q", op)
		}
		if permissions&bit != 0 {
			return Rule{}, fmt.Errorf("duplicate session_access operation %q", op)
		}
		permissions |= bit
	}
	if permissions&Control != 0 {
		permissions |= Read
	}
	return Rule{target: reader.Identity{Name: target.Name, UID: target.UID}, permissions: permissions}, nil
}

func NewIndex() *reader.Index[Rule] { return reader.NewIndex(RuleType, ParseRule) }

// Scope is a point-in-time view. Re-resolve it before delivering queued commands or stream data.
type Scope map[reader.Identity]Permission

// Resolve always includes the authenticated caller's own read and control rights.
// Pass nil when policy is unavailable: external grants then fail closed.
func Resolve(index *reader.Index[Rule], caller reader.Identity) Scope {
	if caller.Name == "" || caller.UID == "" {
		return nil
	}
	scope := Scope{caller: Read | Control}
	if index != nil {
		for _, grant := range index.Grants(caller) {
			for _, set := range grant.Sets {
				for _, entry := range set.Rules {
					scope[entry.Rule.target] |= entry.Rule.permissions
				}
			}
		}
	}
	return scope
}

func (s Scope) Allows(target reader.Identity, permission Permission) bool {
	return permission != 0 && s[target]&permission == permission
}
