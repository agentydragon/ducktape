package rpc

import (
	"context"
	"fmt"

	"github.com/agentydragon/ducktape/agentplane/grpc/rpcerror"
	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	resourcepb "github.com/agentydragon/ducktape/agentplane/policy/api/resourcev1"
	"github.com/agentydragon/ducktape/agentplane/policy/client/adminaccess/adminrule"
	recordspb "github.com/agentydragon/ducktape/agentplane/policy/internal/identitystore/records"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// policyWriter guards the Identity and policy Action mutations. Methods admits direct services by
// role. An Action delegation authorizes only the effective Identity and never inherits the actor's role.
func (s *Service) policyWriter(ctx context.Context) (auth.ServicePrincipal, bool, error) {
	admitted, err := auth.Admitted(ctx)
	if err != nil {
		return auth.ServicePrincipal{}, false, err
	}
	switch caller := admitted.(type) {
	case auth.ServiceAdmission:
		return caller.Caller, false, nil
	case auth.DelegatedServiceIdentityAdmission:
		if caller.Actor.SPIFFEID != peertls.ActionsURI || caller.Provenance.GetAction() == nil {
			break
		}
		uid, err := parseRecordUID(caller.EffectiveCaller.UID)
		if err != nil {
			break
		}
		sets, err := s.policies.ActiveOIDCIdentityPolicySets(ctx, uid)
		if err != nil {
			return auth.ServicePrincipal{}, false, unavailable(ctx, err)
		}
		for _, set := range sets {
			stored, err := storedAs[*recordspb.PolicySet](set)
			if err != nil {
				return auth.ServicePrincipal{}, false, unavailable(ctx, err)
			}
			for _, grant := range stored.GetSpec().GetGrants() {
				if !adminrule.Matches(grant) {
					continue
				}
				rule, err := adminrule.ParseRule(grant)
				if err != nil {
					return auth.ServicePrincipal{}, false, rpcerror.Fail(ctx, codes.Internal, "invalid stored admin grant", fmt.Errorf("PolicySet %s: %w", set.UID, err))
				}
				if rule.Services.Has(resourcepb.AdminAccess_SERVICE_POLICY) {
					return caller.Actor, true, nil
				}
			}
		}
	}
	return auth.ServicePrincipal{}, false, status.Error(codes.PermissionDenied, "an Action delegation requires a PolicyService admin grant to write policy records")
}

func (s *Service) requirePolicyWriter(ctx context.Context) error {
	_, _, err := s.policyWriter(ctx)
	return err
}
