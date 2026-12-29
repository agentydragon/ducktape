// Package sessionaccess resolves permissions on Sessions by their recorded execution Identity.
// The caller remains the authenticated principal. No permission confers the target's credentials.
package sessionaccess

import (
	"github.com/agentydragon/ducktape/agentplane/policy/client/reader"
	"github.com/agentydragon/ducktape/agentplane/policy/client/sessionaccess/sessionrule"
)

type (
	Permission = sessionrule.Permission
	Rule       = sessionrule.Rule
)

const (
	Read             = sessionrule.Read
	Control          = sessionrule.Control
	Create           = sessionrule.Create
	SendInboxMessage = sessionrule.SendInboxMessage
)

func NewIndex() *reader.Index[Rule] {
	return reader.NewIndex(sessionrule.Matches, sessionrule.ParseRule)
}

// Scope is a point-in-time view. Re-resolve it before delivering queued commands or stream data.
type Scope map[reader.Identity]Permission

// Resolve always includes the authenticated caller's own read, control and send rights.
// Pass nil when policy is unavailable: external grants then fail closed.
func Resolve(index *reader.Index[Rule], caller reader.Identity) Scope {
	if caller.UID == "" {
		return nil
	}
	scope := Scope{caller: Read | Control | SendInboxMessage}
	if index != nil {
		for _, grant := range index.Grants(caller) {
			for _, set := range grant.Sets {
				for _, entry := range set.Rules {
					target := entry.Rule.Target
					owner := caller
					if !target.GetSelf() {
						if target.GetName() != "" {
							continue
						}
						var live bool
						if owner, live = index.IdentityByUID(target.GetUid()); !live {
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
