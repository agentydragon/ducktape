package linkage_test

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/action_service/api/operator_action_servicepb"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/linkage"
	"github.com/agentydragon/ducktape/agentplane/action_service/testing/oauthprovider"
	"github.com/agentydragon/ducktape/agentplane/testing/eventually"
	"github.com/agentydragon/ducktape/agentplane/testing/postgres"
)

// due grants tokens that are due for refresh as soon as they are granted: they expire within a minute.
var due = oauthprovider.Options{ExpiresIn: 30, RefreshTokens: true}

func TestATokenDueForRefreshIsRefreshedWhenRead(t *testing.T) {
	f := newFixture(t)
	provider := oauthprovider.New(t, due)
	authority := f.authority(t, provider.Server(testServer))
	link(t, authority, testServer)
	f.changed(t, "the link")
	token, err := authority.Token(t.Context(), testServer)
	if err != nil {
		t.Fatal(err)
	}
	if token.AccessToken != "test-refreshed-token-2" || token.RefreshFailure != nil {
		t.Errorf("the token is %+v", token)
	}
	f.changed(t, "the refresh")
	refreshes := provider.Requests("refresh_token")
	if len(refreshes) != 1 || refreshes[0].Get("refresh_token") != "test-refresh-token-1" ||
		refreshes[0].Get("client_id") != oauthprovider.ClientID {
		t.Errorf("the refreshes sent %v", refreshes)
	}
	if revision := f.tokenRevision(t, testServer); revision != 2 {
		t.Errorf("the refreshed token's revision is %d", revision)
	}
	// The refreshed token is due again, and refreshed again from the refresh token the provider rotated it to.
	if _, err := authority.Token(t.Context(), testServer); err != nil {
		t.Fatal(err)
	}
	if refreshes := provider.Requests("refresh_token"); len(refreshes) != 2 || refreshes[1].Get("refresh_token") != "test-refresh-token-2" {
		t.Errorf("the refreshes sent %v", refreshes)
	}
}

func TestATokenIsRefreshedOnlyWhenDue(t *testing.T) {
	for name, options := range map[string]oauthprovider.Options{
		"an hour from its expiry": {ExpiresIn: 3600, RefreshTokens: true},
		"without an expiry":       {RefreshTokens: true},
		"without a refresh token": {ExpiresIn: 30},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			provider := oauthprovider.New(t, options)
			authority := f.authority(t, provider.Server(testServer))
			link(t, authority, testServer)
			if token, err := authority.Token(t.Context(), testServer); err != nil || token.AccessToken != "test-access-token-1" {
				t.Errorf("the token is %+v, %v", token, err)
			}
			if refreshes := provider.Requests("refresh_token"); len(refreshes) != 0 {
				t.Errorf("the token was refreshed: %v", refreshes)
			}
		})
	}
}

func TestAFailedRefreshIsRecordedAsWhatTheProviderAnswered(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status int
		body   any
		want   operator_action_servicepb.McpLinkageStatus
		action operator_action_servicepb.McpRefreshAction
		error  string
	}{{
		name: "refused", status: http.StatusBadRequest,
		body: map[string]string{"error": "invalid_grant", "error_description": "Token is not active"},
		want: operator_action_servicepb.McpLinkageStatus_MCP_LINKAGE_STATUS_DEGRADED, action: operator_action_servicepb.McpRefreshAction_MCP_REFRESH_ACTION_RECONNECT,
		error: "the OAuth provider refused the token request: invalid_grant: Token is not active",
	}, {
		name: "unavailable", status: http.StatusServiceUnavailable,
		// The token holds until its expiry, so the linkage stays linked while the refresh is retried.
		want: operator_action_servicepb.McpLinkageStatus_MCP_LINKAGE_STATUS_LINKED, action: operator_action_servicepb.McpRefreshAction_MCP_REFRESH_ACTION_RETRYING,
		error: "the token endpoint answered HTTP 503 Service Unavailable",
	}} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			provider := oauthprovider.New(t, due)
			f.timing.FirstRetryDelay = 9 * time.Second
			authority := f.authority(t, provider.Server(testServer))
			link(t, authority, testServer)
			f.changed(t, "the link")
			provider.Refuse(tc.status, tc.body)
			failedAt := time.Now().Truncate(time.Microsecond)
			token, err := authority.Token(t.Context(), testServer)
			if err != nil {
				t.Fatal(err)
			}
			f.changed(t, "the failed refresh")
			if token.AccessToken != "test-access-token-1" || token.RefreshFailure == nil {
				t.Errorf("the token is %+v", token)
			}
			linked := linkageOf(t, authority, testServer)
			failure := linked.GetRefreshFailure()
			if linked.GetStatus() != tc.want || failure.GetAction() != tc.action || failure.GetError() != tc.error ||
				failure.GetAttempts() != 1 {
				t.Errorf("the linkage is %v", linked)
			}
			// A refusal waits for the operator; a transient failure uses the configured delay.
			switch retryAt := failure.GetRetryAt(); tc.action {
			case operator_action_servicepb.McpRefreshAction_MCP_REFRESH_ACTION_RECONNECT:
				if retryAt != nil {
					t.Errorf("a refused refresh is retried at %v", retryAt.AsTime())
				}
			default:
				if delay := retryAt.AsTime().Sub(failedAt); delay < f.timing.FirstRetryDelay || delay > time.Since(failedAt)+f.timing.FirstRetryDelay {
					t.Errorf("the refresh is retried %v after it failed", delay)
				}
			}
			if _, err := authority.Token(t.Context(), testServer); err != nil {
				t.Fatal(err)
			}
			if refreshes := provider.Requests("refresh_token"); len(refreshes) != 1 {
				t.Errorf("%d refreshes before the next was due", len(refreshes))
			}
		})
	}
}

func TestOneReplicaAtATimeRefreshesAToken(t *testing.T) {
	f := newFixture(t)
	provider := oauthprovider.New(t, due)
	server := provider.Server(testServer)
	f.timing.ClaimTTL = 42 * time.Second
	first, second := f.authority(t, server), f.authority(t, server)
	link(t, first, testServer)
	release := provider.Hold()
	defer release()
	blocker, err := f.db.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer blocker.Rollback()
	if _, err := blocker.ExecContext(t.Context(), "SELECT 1 FROM mcp_oauth_token_state FOR UPDATE"); err != nil {
		t.Fatal(err)
	}
	pid := postgres.BackendPID(t, t.Context(), blocker)
	refreshed := make(chan *linkage.Token, 1)
	go func() {
		token, err := first.Token(context.Background(), testServer)
		if err != nil {
			t.Error(err)
		}
		refreshed <- token
	}()
	// The whole claim duration must still be available after the wait for the token row.
	eventually.Eventually(t, "refresh waiting for the token row", func() bool {
		var waiting bool
		if err := f.db.QueryRowContext(t.Context(), "SELECT EXISTS (SELECT FROM pg_stat_activity WHERE $1 = ANY(pg_blocking_pids(pid)))", pid).Scan(&waiting); err != nil {
			t.Fatal(err)
		}
		return waiting
	})
	var before time.Time
	if err := blocker.QueryRowContext(t.Context(), "SELECT clock_timestamp()").Scan(&before); err != nil {
		t.Fatal(err)
	}
	if err := blocker.Commit(); err != nil {
		t.Fatal(err)
	}
	eventually.Eventually(t, "the first replica's refresh", func() bool { return len(provider.Requests("refresh_token")) == 1 })
	var expires, after time.Time
	if err := f.db.QueryRowContext(t.Context(), "SELECT refresh_claim_expires_at, clock_timestamp() FROM mcp_oauth_token_state").Scan(&expires, &after); err != nil {
		t.Fatal(err)
	}
	if expires.Before(before.Add(f.timing.ClaimTTL)) || expires.After(after.Add(f.timing.ClaimTTL)) {
		t.Errorf("claim started at %v, want between %v and %v", expires.Add(-f.timing.ClaimTTL), before, after)
	}
	// The first replica's claim holds the token: the second serves it as it stands.
	token, err := second.Token(t.Context(), testServer)
	if err != nil || token.AccessToken != "test-access-token-1" {
		t.Errorf("the second replica's token is %+v, %v", token, err)
	}
	release()
	if token := <-refreshed; token.AccessToken != "test-refreshed-token-2" {
		t.Errorf("the first replica's token is %+v", token)
	}
	if refreshes := provider.Requests("refresh_token"); len(refreshes) != 1 {
		t.Errorf("%d refreshes", len(refreshes))
	}
}

func TestRunRefreshesTheTokensDueUnasked(t *testing.T) {
	f := newFixture(t)
	f.timing.SweepInterval = 50 * time.Millisecond
	provider := oauthprovider.New(t, oauthprovider.Options{ExpiresIn: 3600, RefreshTokens: true})
	authority := f.authority(t, provider.Server(testServer))
	link(t, authority, testServer)
	f.changed(t, "the link")
	if _, err := f.db.ExecContext(t.Context(), "UPDATE mcp_oauth_token_state SET expires_at = now() + interval '30 seconds'"); err != nil {
		t.Fatal(err)
	}
	ctx, stop := context.WithCancel(t.Context())
	ran := make(chan struct{})
	go func() {
		defer close(ran)
		authority.Run(ctx)
	}()
	f.changed(t, "the sweep's refresh")
	if _, err := f.db.ExecContext(t.Context(), "UPDATE mcp_oauth_token_state SET expires_at = now() + interval '30 seconds'"); err != nil {
		t.Fatal(err)
	}
	f.changed(t, "the next sweep's refresh")
	stop()
	<-ran
	if refreshes := provider.Requests("refresh_token"); len(refreshes) != 2 {
		t.Errorf("%d refreshes", len(refreshes))
	}
	if token, err := authority.Token(t.Context(), testServer); err != nil || token.AccessToken != "test-refreshed-token-3" {
		t.Errorf("the token is %+v, %v", token, err)
	}
}
