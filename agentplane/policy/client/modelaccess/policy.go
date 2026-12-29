// Package modelaccess resolves which inference models an Identity may call.
package modelaccess

import (
	"github.com/agentydragon/ducktape/agentplane/policy/client/modelaccess/modelrule"
	"github.com/agentydragon/ducktape/agentplane/policy/client/reader"
)

type Rule = modelrule.Rule

func NewIndex() *reader.Index[Rule] {
	return reader.NewIndex(modelrule.Matches, modelrule.ParseRule)
}

// Granted reports whether a live binding of the caller grants the exact model. No model is granted
// by default, and a nil index grants none.
func Granted(index *reader.Index[Rule], caller reader.Identity, model string) bool {
	if index == nil {
		return false
	}
	for _, grant := range index.Grants(caller) {
		for _, set := range grant.Sets {
			for _, entry := range set.Rules {
				if entry.Rule.Names.Has(model) {
					return true
				}
			}
		}
	}
	return false
}
