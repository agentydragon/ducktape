// Package sessionaccess resolves permissions on Sessions by their recorded execution Identity.
// The caller remains the authenticated principal. No permission confers the target's credentials.
package sessionaccess

import (
	"github.com/agentydragon/ducktape/agentplane/policy/reader"
	"github.com/agentydragon/ducktape/agentplane/policy/sessionaccess/sessionrule"
)

type (
	Permission = sessionrule.Permission
	Rule       = sessionrule.Rule
)

const (
	RuleType = sessionrule.RuleType
	Read     = sessionrule.Read
	Control  = sessionrule.Control
	Create   = sessionrule.Create
)

func NewIndex() *reader.Index[Rule] { return reader.NewIndex(RuleType, sessionrule.ParseRule) }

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
					target := entry.Rule.Target
					owner := reader.Identity{Name: target.Name, UID: string(target.UID)}
					if owner.Name == "" {
						// Dispatcher and History still key their owner filters by both fields.
						owner = index.IdentityByUID(owner.UID)
						if owner.Name == "" {
							continue
						}
					}
					scope[owner] |= entry.Rule.Permissions
				}
			}
		}
	}
	return scope
}

func (s Scope) Allows(target reader.Identity, permission Permission) bool {
	return permission != 0 && s[target]&permission == permission
}
