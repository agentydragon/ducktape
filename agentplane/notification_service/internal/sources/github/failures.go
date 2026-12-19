package github

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/agentydragon/ducktape/agentplane/notification_service/internal/sources/github/client"
	githubstate "github.com/agentydragon/ducktape/agentplane/notification_service/internal/sources/github/state" // Distinguishes GitHub persistence from local state values.
	model "github.com/agentydragon/ducktape/agentplane/notification_service/model"
	"github.com/agentydragon/ducktape/agentplane/protosettings"
)

// refreshFailed records a failed refresh on its shared row and returns the deferral that ends the reconcile until
// the row may be refreshed again. An error that is none of the client's typed failures is returned as it is, and
// the lease runs out.
func (p *Provider) refreshFailed(ctx context.Context, lease githubstate.RefreshLease, cause error) error {
	var deferred *githubstate.RefreshDeferredError
	if errors.As(cause, &deferred) {
		retry, err := p.state.ReleaseDeferred(ctx, lease, deferred, p.apiRetry)
		if err != nil {
			return err
		}
		return retry
	}
	failure, ok := classify(cause)
	if !ok {
		return cause
	}
	retry := p.failureRetry
	if failure.retry > 0 {
		retry = protosettings.Fixed(failure.retry)
	}
	until, err := p.state.Fail(ctx, lease, failure.kind, failure.message, retry)
	if err != nil {
		return err
	}
	slog.WarnContext(ctx, "GitHub shared refresh failed", "key", lease.Key, "cause", failure.message,
		"retry_seconds", time.Until(until).Seconds())
	return &githubstate.RefreshDeferredError{Until: until}
}

// refreshFailure is how a refresh's error shows on the shared row: the message is safe to show, never an upstream
// body or a token.
type refreshFailure struct {
	kind    model.SourceFailureKind
	message string
	// retry is a wait GitHub named; zero means the configured source_failure_retry.
	retry time.Duration
}

// classify sorts the client's typed errors, and reports false for any other error: a caller that went away, or a
// bug.
func classify(err error) (refreshFailure, bool) {
	var limited *client.RateLimitedError
	var denied *client.AccessError
	var changed *client.SourceChangedError
	var status *client.StatusError
	var transport *client.TransportError
	var invalid *client.InvalidResponseError
	switch {
	case errors.As(err, &limited):
		return refreshFailure{model.FailureRateLimited, err.Error(), time.Duration(limited.RetrySeconds) * time.Second}, true
	case errors.As(err, &denied):
		return refreshFailure{model.FailureAccessDenied, err.Error(), 0}, true
	case errors.As(err, &changed):
		return refreshFailure{model.FailureSourceChanged, err.Error(), 0}, true
	case errors.As(err, &status):
		kind := model.FailureProcessingError
		if status.StatusCode >= 500 {
			kind = model.FailureUnavailable
		}
		return refreshFailure{kind, err.Error(), 0}, true
	case errors.As(err, &transport):
		return refreshFailure{model.FailureUnavailable, "GitHub request failed", 0}, true
	case errors.As(err, &invalid):
		return refreshFailure{model.FailureProcessingError, "GitHub returned an invalid response", 0}, true
	}
	return refreshFailure{}, false
}
