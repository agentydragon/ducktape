// Package routeaccess resolves which LLM routes an Identity may call.
package routeaccess

import (
	"github.com/agentydragon/ducktape/agentplane/policy/client/reader"
	"github.com/agentydragon/ducktape/agentplane/policy/client/routeaccess/routerule"
)

type Rule = routerule.Rule

func NewIndex() *reader.Index[Rule] {
	return reader.NewIndex(routerule.Matches, routerule.ParseRule)
}

// Granted reports whether a live binding of the caller grants the exact route. No route is granted
// by default, and a nil index grants none.
func Granted(index *reader.Index[Rule], caller reader.Identity, route string) bool {
	if index == nil {
		return false
	}
	for _, grant := range index.Grants(caller) {
		for _, set := range grant.Sets {
			for _, entry := range set.Rules {
				if entry.Rule.Names.Has(route) {
					return true
				}
			}
		}
	}
	return false
}
