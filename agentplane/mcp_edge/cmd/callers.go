package main

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	"github.com/agentydragon/ducktape/agentplane/mcp_edge/internal/connections"
	"github.com/agentydragon/ducktape/agentplane/policy/identitycache"
	"github.com/agentydragon/ducktape/agentplane/policy/identityclaims"
	policypb "github.com/agentydragon/ducktape/agentplane/policy/v1"
)

// identitySource is what the edge needs of an Identity view: the picker list, exact UID checks, and readiness.
type identitySource interface {
	connections.IdentityCatalog
	auth.IdentityUIDReader
	ready() bool
}

// startIdentities follows Identities through PolicyService; stop ends it.
func startIdentities(ctx context.Context, c config) (identitySource, func(), error) {
	cache, stop, err := identitycache.Start(ctx, c.policyService(), identitycache.StandardGrace)
	if err != nil {
		return nil, nil, err
	}
	return cachedIdentities{cache}, stop, nil
}

func secondsDuration(seconds float64) time.Duration {
	return time.Duration(seconds * float64(time.Second))
}

// startClaims returns the Claimer the settings select: one over its own connection to PolicyService, authenticated by
// the edge's SVID (the server derives the `connection` claim kind from it), or ClaimsOff.
func startClaims(c config) (*connections.Claimer, func(), error) {
	if !c.identityClaimsEnabled() {
		return connections.ClaimsOff(), func() {}, nil
	}
	connection, err := c.policyService().Dial()
	if err != nil {
		return nil, nil, fmt.Errorf("dial PolicyService for Identity claims: %w", err)
	}
	claims := identityclaims.NewClient(policypb.NewPolicyServiceClient(connection))
	return connections.NewClaimer(claims, secondsDuration(c.settings.GetIdentityClaims().GetCallTimeoutSeconds())), func() { _ = connection.Close() }, nil
}

// cachedIdentities is the PolicyService-backed view; a stale view lists nothing and is not ready.
type cachedIdentities struct{ *identitycache.Cache }

func (i cachedIdentities) ConnectionIdentities() ([]auth.Identity, bool) {
	listed, err := i.List()
	return listed, err == nil
}

func (i cachedIdentities) ready() bool {
	_, err := i.List()
	if err != nil {
		slog.Warn("MCP edge Identity view unavailable", "error", err)
	}
	return err == nil
}
