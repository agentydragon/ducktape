package client

import (
	"context"
	"net/http"
	"time"
)

// RequestBudget accounts for HTTP requests made in one leased operation. Installation
// zero identifies App-authenticated discovery. installationID also identifies any token
// mints needed to read with that installation.
type RequestBudget interface {
	Take(ctx context.Context, installationID int64) error
	Block(ctx context.Context, installationID int64, until time.Time) error
}

type (
	budgetKey            struct{}
	installationScopeKey struct{}
)

func WithRequestBudget(ctx context.Context, budget RequestBudget) context.Context {
	return context.WithValue(ctx, budgetKey{}, budget)
}

type budgetError struct{ error }

func (e *budgetError) Unwrap() error { return e.error }

// budgetTransport sits below the signing transports so a token mint and every page count.
type budgetTransport struct {
	next http.RoundTripper
	now  func() time.Time
}

func (t budgetTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	ctx := req.Context()
	budget, _ := ctx.Value(budgetKey{}).(RequestBudget)
	if budget == nil {
		return t.next.RoundTrip(req)
	}
	installationID, _ := ctx.Value(installationScopeKey{}).(int64)
	if err := budget.Take(ctx, installationID); err != nil {
		return nil, &budgetError{err}
	}
	response, err := t.next.RoundTrip(req)
	if err != nil {
		return response, err
	}
	switch {
	case rateLimited(response), response.Header.Get("X-RateLimit-Remaining") == "0":
		at := t.now()
		until := at.Add(time.Duration(retrySeconds(response.Header, at)) * time.Second)
		if err := budget.Block(ctx, installationID, until); err != nil {
			response.Body.Close()
			return nil, &budgetError{err}
		}
	}
	return response, nil
}
