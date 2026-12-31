// Package adminaccess resolves service-wide operator grants from shared policy watches.
package adminaccess

import (
	resourcepb "github.com/agentydragon/ducktape/agentplane/policy/api/resourcev1"
	"github.com/agentydragon/ducktape/agentplane/policy/client/adminaccess/adminrule"
	"github.com/agentydragon/ducktape/agentplane/policy/client/reader"
)

func NewIndex() *reader.Index[adminrule.Rule] {
	return reader.NewIndex(adminrule.Matches, adminrule.ParseRule)
}

// Granted requires a live binding addressed to the exact caller UID. An allIdentities binding
// can never grant admin, even if the stored policy is inconsistent.
func Granted(index *reader.Index[adminrule.Rule], caller reader.Identity, service resourcepb.AdminAccess_Service) bool {
	if index == nil {
		return false
	}
	for _, grant := range index.Bindings(caller) {
		if grant.Binding.GetSpec().GetSubject().GetIdentity() == nil {
			continue
		}
		for _, set := range grant.Sets {
			for _, entry := range set.Rules {
				if entry.Rule.Services.Has(service) {
					return true
				}
			}
		}
	}
	return false
}
