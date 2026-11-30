package main

import (
	"context"

	"github.com/agentydragon/ducktape/agentplane/policy/identitycache"
)

// startIdentities follows Identities through PolicyService, which every Identity reader in the process shares; stop
// ends that view.
func startIdentities(ctx context.Context, c config) (*identitycache.Cache, func(), error) {
	cache, stop, err := identitycache.Start(ctx, c.PolicyService, identitycache.StandardGrace)
	if err != nil {
		return nil, nil, err
	}
	if err := cache.WaitCurrent(ctx); err != nil {
		stop()
		return nil, nil, err
	}
	return cache, stop, nil
}
