// Package sessionrule parses Session grants without depending on the policy reader.
package sessionrule

import (
	"errors"
	"fmt"

	policyapi "github.com/agentydragon/ducktape/agentplane/policy/api/v1alpha1"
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
	Target      policyapi.SessionIdentity
	Permissions Permission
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
	return Rule{Target: *target, Permissions: permissions}, nil
}
