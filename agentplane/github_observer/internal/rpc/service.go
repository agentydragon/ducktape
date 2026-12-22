// Package rpc runs the GitHub provider client against the Session Dispatcher.
package rpc

import (
	"context"
	"time"

	githubstate "github.com/agentydragon/ducktape/agentplane/github_observer/internal/sources/github/state" // Distinguishes GitHub persistence from local state values.
	"github.com/agentydragon/ducktape/agentplane/github_observer/internal/subscriptionstore"
	githubmodel "github.com/agentydragon/ducktape/agentplane/subscriptions/github/model" // Distinguishes GitHub-owned types from common notification model types.
)

// GitHub authorizes a GitHub source: it returns the access the service's GitHub App reads the source under, or
// the client's typed errors (package github/client) when it cannot.
type GitHub interface {
	Authorize(ctx context.Context, source githubmodel.Source) (githubstate.AccessKey, error)
}

type Options struct {
	Store          *subscriptionstore.Store
	GitHub         GitHub
	RequestTimeout time.Duration
}
