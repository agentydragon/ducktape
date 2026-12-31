// Package adminrule parses service-wide operator grants.
package adminrule

import (
	"errors"

	"buf.build/go/protovalidate"
	resourcepb "github.com/agentydragon/ducktape/agentplane/policy/api/resourcev1"
	"k8s.io/apimachinery/pkg/util/sets"
)

type Rule struct {
	Services sets.Set[resourcepb.AdminAccess_Service]
}

func Matches(g *resourcepb.Grant) bool { return g.GetAdmin() != nil }

func ParseRule(g *resourcepb.Grant) (Rule, error) {
	admin := g.GetAdmin()
	if admin == nil {
		return Rule{}, errors.New("missing admin grant")
	}
	if err := protovalidate.Validate(admin); err != nil {
		return Rule{}, err
	}
	return Rule{Services: sets.New(admin.GetServices()...)}, nil
}
