// Package sessionrule parses Session grants without depending on the policy reader.
package sessionrule

import (
	"errors"
	"fmt"

	resourcepb "github.com/agentydragon/ducktape/agentplane/policy/api/resourcev1"
	"github.com/google/uuid"
)

func Matches(g *resourcepb.Grant) bool { return g.GetSession() != nil }

type Permission uint8

const (
	Read Permission = 1 << iota
	Control
	Create
	// SendInboxMessage appends messages to the target Identity's Session inboxes.
	SendInboxMessage
)

type Rule struct {
	Target      *resourcepb.SessionIdentity
	Permissions Permission
}

func ParseRule(g *resourcepb.Grant) (Rule, error) {
	r := g.GetSession()
	target := r.GetTargetIdentity()
	if target == nil || len(r.Operations) == 0 {
		return Rule{}, errors.New("session_access requires a target Identity and operations")
	}
	if target.GetSelf() {
		if target.GetName() != "" || target.GetUid() != "" {
			return Rule{}, errors.New("a self target Identity takes no name or UID")
		}
	} else if err := uuid.Validate(target.GetUid()); err != nil {
		return Rule{}, errors.New("target Identity UID must be a valid UUID")
	}
	var permissions Permission
	for _, op := range r.Operations {
		var bit Permission
		switch op {
		case resourcepb.SessionAccess_OPERATION_READ:
			bit = Read
		case resourcepb.SessionAccess_OPERATION_CONTROL:
			bit = Control
		case resourcepb.SessionAccess_OPERATION_CREATE:
			bit = Create
		case resourcepb.SessionAccess_OPERATION_SEND_INBOX_MESSAGE:
			bit = SendInboxMessage
		default:
			return Rule{}, fmt.Errorf("unknown session_access operation %q", op)
		}
		if permissions&bit != 0 {
			return Rule{}, fmt.Errorf("duplicate session_access operation %q", op)
		}
		permissions |= bit
	}
	if target.GetSelf() && permissions != Create {
		return Rule{}, errors.New("a self target takes only create: an Identity already reads, controls and messages its own Sessions")
	}
	if permissions&Control != 0 {
		permissions |= Read
	}
	return Rule{Target: target, Permissions: permissions}, nil
}
