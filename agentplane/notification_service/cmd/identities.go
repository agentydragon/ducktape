package main

import (
	"context"

	"github.com/agentydragon/ducktape/agentplane/policy/identitycache"
	policypb "github.com/agentydragon/ducktape/agentplane/policy/v1"
)

// startIdentities follows Identities through PolicyService, which every Identity reader in the process shares; stop
// ends that view.
func startIdentities(ctx context.Context, c config) (policypb.PolicyServiceClient, *identitycache.Cache, func(), error) {
	policy, cache, stop, err := identitycache.Connect(ctx, c.PolicyService, identitycache.StandardGrace)
	if err != nil {
		return nil, nil, nil, err
	}
	if err := cache.WaitCurrent(ctx); err != nil {
		stop()
		return nil, nil, nil, err
	}
	return policy, cache, stop, nil
}
