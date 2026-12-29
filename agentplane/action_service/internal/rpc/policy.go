package rpc

import (
	"context"
	"sync"
	"time"

	"github.com/agentydragon/ducktape/agentplane/action_service/api/action_servicepb"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/admission/grpcgate"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/admission/policyview"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/store"
	"github.com/agentydragon/ducktape/agentplane/canonicaluuid"
	"github.com/agentydragon/ducktape/agentplane/policy/client/reader"
	"google.golang.org/grpc"
	"google.golang.org/protobuf/proto"
)

func (s *Service) GetActionPolicy(ctx context.Context, request *action_servicepb.GetActionPolicyRequest) (*action_servicepb.GetActionPolicyResponse, error) {
	policy, err := s.actionPolicy(ctx, request.IdentityUid, request.ProtoReflect().GetUnknown(), true)
	if err != nil {
		return nil, err
	}
	return &action_servicepb.GetActionPolicyResponse{ActionPolicy: policy}, nil
}

// actionPolicy resolves GetActionPolicy's and WatchActionPolicy's shared selector. unknown is the request's unknown
// fields.
func (s *Service) actionPolicy(ctx context.Context, identityUID *string, unknown []byte, refresh bool) (*action_servicepb.CallerActionPolicy, error) {
	var subject reader.Identity
	viewer := policyview.Workload
	switch principal := grpcgate.Admitted(ctx).Principal.(type) {
	case store.IdentityPrincipal:
		subject = reader.Identity{UID: principal.Identity.UID}
	case store.OperatorPrincipal:
		viewer = policyview.Operator
	}
	// A retired selector must never fall back to the caller's own policy.
	if len(unknown) != 0 {
		return nil, invalidRequest("unknown policy selector")
	}
	switch {
	case identityUID != nil:
		if !canonicaluuid.Valid(*identityUID) {
			return nil, invalidRequest("identity_uid must be a canonical UUID")
		}
		subject, _ = s.policy.Rules.IdentityByUID(*identityUID)
	case subject.UID == "":
		return nil, invalidRequest("name an Identity: only an Identity caller has a policy of its own")
	}
	// The policy read may land on a different replica than ListActionGroups.
	// Warm missing rosters on opening, never in response to a watch wakeup.
	if refresh {
		s.catalog.Refresh(ctx)
		var wg sync.WaitGroup
		for _, group := range s.catalog.Groups() {
			if group.CallerProfileID != "" && group.ObservedActions == nil {
				wg.Go(func() { group.Current(ctx) })
			}
		}
		wg.Wait()
	}
	return policyview.View(s.policy, subject, viewer, s.catalog), nil
}

// WatchActionPolicy follows the same view and authorization as GetActionPolicy. Subscribing before each read
// prevents a change between the read and the wait from being lost.
func (s *Service) WatchActionPolicy(request *action_servicepb.WatchActionPolicyRequest, stream grpc.ServerStreamingServer[action_servicepb.WatchActionPolicyResponse]) error {
	ctx := stream.Context()
	writeCtx, stopWrites := watchWriteContext(ctx, s.gate)
	defer stopWrites()
	recheck := time.NewTicker(recheckInterval)
	defer recheck.Stop()
	var previous *action_servicepb.CallerActionPolicy
	for {
		catalogChanged := s.catalog.Changed()
		rulesChanged := s.policy.Rules.Changed()
		healthChanged := s.policy.Health.Changed()
		current, err := s.actionPolicy(ctx, request.IdentityUid, request.ProtoReflect().GetUnknown(), previous == nil)
		if err != nil {
			return err
		}
		if !proto.Equal(previous, current) {
			if err := send(ctx, writeCtx, s.gate, s.WatchWriteTimeout, stream, &action_servicepb.WatchActionPolicyResponse{ActionPolicy: current}); err != nil {
				return err
			}
			previous = current
		}
		select {
		case <-catalogChanged:
		case <-rulesChanged:
		case <-healthChanged:
		case <-recheck.C:
			if err := s.gate.Recheck(ctx); err != nil {
				return err
			}
		case <-s.gate.DrainingContext().Done():
			return grpcgate.ErrDraining
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}
