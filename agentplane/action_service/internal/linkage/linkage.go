// Package linkage holds the OAuth linkages operators make to the configured MCP servers, in the Action Service's
// PostgreSQL database: the authorization code flow that links an account, its public callback and the shared Client
// ID Metadata Document, the refresh of each linked token, and the token the MCP executor sends a server. One token
// family serves each server, whichever replica asks: a refresh claims the token first, so one replica at a time
// spends its refresh token.
//
// Every commit that changes a linkage or its token notifies UpdatesChannel, with no payload.
package linkage

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"time"

	"github.com/agentydragon/ducktape/agentplane/action_service/actionconfig"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/sqlcdb"

	"github.com/agentydragon/ducktape/agentplane/action_service/api/operator_action_servicepb"
	"github.com/agentydragon/ducktape/agentplane/observability"
	"github.com/agentydragon/ducktape/agentplane/postgres"

	"github.com/modelcontextprotocol/go-sdk/oauthex"
	"google.golang.org/protobuf/types/known/timestamppb"
)

const (
	// UpdatesChannel is notified, with no payload, by every commit that changes a linkage or its token.
	UpdatesChannel = "agentplane_mcp_linkage_updates"
	// ClientMetadataPath serves the shared Client ID Metadata Document.
	ClientMetadataPath = "/oauth/client-metadata.json"

	// flowLifetime is how long a started link waits for its callback.
	flowLifetime = 10 * time.Minute
)

// Errors a caller can act on. Every other failure is the database's, or a stored row no message can show.
var (
	ErrUnknownServer      = errors.New("unknown MCP server")
	ErrUnconfiguredScopes = errors.New("requested OAuth scopes are not configured for this MCP server")
	// ErrInvalidFlow is a callback whose state names no flow, or one that finished or expired.
	ErrInvalidFlow = errors.New("OAuth linkage flow is invalid or expired")
)

// UnusableError is a server whose OAuth metadata cannot start a link.
type UnusableError struct{ Reason string }

func (e *UnusableError) Error() string { return e.Reason }

// RefreshAction is what a failed refresh asks for, stored as `mcp_oauth_token_state.refresh_failure_action`.
type RefreshAction string

const (
	// RefreshReconnect: the provider refused the refresh, and an operator links the account again.
	RefreshReconnect RefreshAction = "reconnect"
	// RefreshRetrying: the refresh failed in a way that may pass, and the service tries again.
	RefreshRetrying RefreshAction = "retrying"
)

// parseAction reads a stored action.
func parseAction(stored *string) (*RefreshAction, error) {
	if stored == nil {
		return nil, nil
	}
	var action RefreshAction
	switch *stored {
	case string(RefreshReconnect):
		action = RefreshReconnect
	case string(RefreshRetrying):
		action = RefreshRetrying
	default:
		return nil, fmt.Errorf("stored refresh failure action %q is not one this service knows", *stored)
	}
	return &action, nil
}

var refreshActions = map[RefreshAction]operator_action_servicepb.McpRefreshAction{
	RefreshReconnect: operator_action_servicepb.McpRefreshAction_MCP_REFRESH_ACTION_RECONNECT,
	RefreshRetrying:  operator_action_servicepb.McpRefreshAction_MCP_REFRESH_ACTION_RETRYING,
}

// Token is what a server's linkage holds now, which the MCP executor sends the server.
type Token struct {
	AccessToken string
	// ExpiresAt is when AccessToken lapses; nil when the provider gave no expiry.
	ExpiresAt *time.Time
	// RefreshFailure is what the latest refresh asks for; nil when it did not fail.
	RefreshFailure *RefreshAction
}

// Timing controls OAuth requests and proactive token refresh.
type Timing struct {
	ClaimTTL, SweepInterval        time.Duration
	FirstRetryDelay, MaxRetryDelay time.Duration
	DiscoveryTimeout, TokenTimeout time.Duration
}

// TimingFromSettings accepts a validated block or an older file without one.
func TimingFromSettings(t *actionconfig.LinkageTiming) Timing {
	if t == nil {
		return Timing{
			ClaimTTL: 30 * time.Second, SweepInterval: 30 * time.Second,
			FirstRetryDelay: 30 * time.Second, MaxRetryDelay: 15 * time.Minute,
			DiscoveryTimeout: 10 * time.Second, TokenTimeout: 15 * time.Second,
		}
	}
	return Timing{
		ClaimTTL: t.GetClaimTtl().AsDuration(), SweepInterval: t.GetSweepInterval().AsDuration(),
		FirstRetryDelay: t.GetFirstRetryDelay().AsDuration(), MaxRetryDelay: t.GetMaxRetryDelay().AsDuration(),
		DiscoveryTimeout: t.GetDiscoveryTimeout().AsDuration(), TokenTimeout: t.GetTokenTimeout().AsDuration(),
	}
}

// Authority links operators' accounts to the configured MCP servers, refreshes their tokens and serves them.
type Authority struct {
	db      *sql.DB
	timing  Timing
	servers map[string]*actionconfig.McpServer
	// sharedClientID is the shared Client ID Metadata Document's URL; empty when no server uses it.
	sharedClientID string
	// document is the shared Client ID Metadata Document, as served; nil when no server uses it.
	document []byte
	// discovery and tokens reach the servers and their authorization servers, and follow no redirect.
	discovery, tokens *http.Client
}

// New is the Authority of the servers, over the database db. servers and metadata must pass Validate.
func New(db *sql.DB, servers map[string]*actionconfig.McpServer, metadata *actionconfig.McpClientMetadata, timing Timing) (*Authority, error) {
	a := &Authority{
		db: db, timing: timing, servers: servers, sharedClientID: metadata.GetUrl(),
		discovery: httpClient(timing.DiscoveryTimeout), tokens: httpClient(timing.TokenTimeout),
	}
	if metadata == nil {
		return a, nil
	}
	redirects := map[string]bool{}
	for _, server := range servers {
		if server.GetUseSharedCimd() {
			redirects[server.GetRedirectUri()] = true
		}
	}
	document, err := json.Marshal(struct {
		ClientID string `json:"client_id"`
		oauthex.ClientRegistrationMetadata
	}{metadata.GetUrl(), oauthex.ClientRegistrationMetadata{
		RedirectURIs: slices.Sorted(maps.Keys(redirects)), TokenEndpointAuthMethod: "none",
		GrantTypes: []string{"authorization_code", "refresh_token"}, ResponseTypes: []string{"code"},
		ClientName: metadata.GetClientName(),
	}})
	if err != nil {
		return nil, err
	}
	a.document = document
	return a, nil
}

func httpClient(timeout time.Duration) *http.Client {
	return &http.Client{
		// http.DefaultTransport dials as the process does: a server or its authorization server may be in the
		// cluster, at a private address.
		Transport:     observability.HTTPTransport(http.DefaultTransport),
		Timeout:       timeout,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

func (a *Authority) server(serverID string) (*actionconfig.McpServer, error) {
	server, configured := a.servers[serverID]
	if !configured {
		return nil, ErrUnknownServer
	}
	return server, nil
}

// clientID is the client the server's authorization server knows this service as.
func (a *Authority) clientID(server *actionconfig.McpServer) string {
	if server.GetUseSharedCimd() {
		return a.sharedClientID
	}
	return server.GetClientId()
}

// now is the time a write records: PostgreSQL keeps microseconds, so a value read back equals the one written.
func now() time.Time { return time.Now().UTC().Truncate(time.Microsecond) }

func (a *Authority) transaction(ctx context.Context, f func(*sql.Tx) error) error {
	return postgres.Transaction(ctx, a.db, sql.TxOptions{}, f)
}

func notify(ctx context.Context, tx *sql.Tx) error {
	return postgres.Notify(ctx, tx, UpdatesChannel, "")
}

// scopesJSON is scopes as a JSON column holds them: a list, never null.
func scopesJSON(scopes []string) ([]byte, error) {
	if scopes == nil {
		scopes = []string{}
	}
	return json.Marshal(scopes)
}

// Linkages are the linkages of the configured servers, by server ID, and when one of them next changes with no commit:
// when the first linked token expires; nil when no linked token does.
func (a *Authority) Linkages(ctx context.Context) ([]*operator_action_servicepb.McpServerLinkage, *time.Time, error) {
	var views []*operator_action_servicepb.McpServerLinkage
	var lapse *time.Time
	err := a.read(ctx, func(tx *sql.Tx) error {
		var err error
		views, lapse, err = a.views(ctx, tx, slices.Sorted(maps.Keys(a.servers)))
		return err
	})
	return views, lapse, err
}

// read runs f on one snapshot, so a linkage and its token agree.
func (a *Authority) read(ctx context.Context, f func(*sql.Tx) error) error {
	return postgres.ReadTransaction(ctx, a.db, postgres.SnapshotOptions(), f)
}

// stored is a server's linkage row, and the token it holds.
type stored struct {
	scopes []string
	// linked is whether the linkage holds a token; the fields below are the token's.
	linked        bool
	expiresAt     *time.Time
	failureAction *string
	failureError  *string
	failures      *int32
	retryAt       *time.Time
}

// views are the linkages of the configured servers serverIDs, in their order, and when the first of their linked
// tokens expires; nil when none does.
func (a *Authority) views(ctx context.Context, tx *sql.Tx, serverIDs []string) ([]*operator_action_servicepb.McpServerLinkage, *time.Time, error) {
	rows, err := sqlcdb.New(tx).Linkages(ctx, serverIDs)
	if err != nil {
		return nil, nil, err
	}
	found := map[string]*stored{}
	for _, link := range rows {
		serverID, scopes := link.ServerID, link.Scopes
		row := stored{linked: link.Linked, expiresAt: link.ExpiresAt, failureAction: link.RefreshFailureAction, failureError: link.RefreshFailureError, retryAt: link.RefreshRetryAt}
		if link.RefreshFailureCount.Valid {
			row.failures = &link.RefreshFailureCount.Int32
		}
		if err := json.Unmarshal(scopes, &row.scopes); err != nil {
			return nil, nil, fmt.Errorf("stored scopes of MCP server %s: %w", serverID, err)
		}
		found[serverID] = &row
	}
	at := time.Now()
	views := make([]*operator_action_servicepb.McpServerLinkage, len(serverIDs))
	var lapse *time.Time
	for i, serverID := range serverIDs {
		row := found[serverID]
		if views[i], err = view(a.servers[serverID], row, at); err != nil {
			return nil, nil, err
		}
		if views[i].GetStatus() == operator_action_servicepb.McpLinkageStatus_MCP_LINKAGE_STATUS_LINKED &&
			row.expiresAt != nil && (lapse == nil || row.expiresAt.Before(*lapse)) {
			lapse = row.expiresAt
		}
	}
	return views, lapse, nil
}

// view is the server's linkage at the time at, from its row, which is nil when the server never had a linkage.
func view(server *actionconfig.McpServer, row *stored, at time.Time) (*operator_action_servicepb.McpServerLinkage, error) {
	v := &operator_action_servicepb.McpServerLinkage{
		ServerId: server.GetServerId(), ServerUrl: server.GetServerUrl(), Status: operator_action_servicepb.McpLinkageStatus_MCP_LINKAGE_STATUS_UNLINKED,
		Scopes: server.GetScopes(),
	}
	if row == nil {
		return v, nil
	}
	v.Scopes = row.scopes
	if !row.linked {
		return v, nil
	}
	action, err := parseAction(row.failureAction)
	if err != nil {
		return nil, err
	}
	switch {
	case action != nil && *action == RefreshReconnect:
		v.Status = operator_action_servicepb.McpLinkageStatus_MCP_LINKAGE_STATUS_DEGRADED
	case row.expiresAt != nil && !row.expiresAt.After(at):
		v.Status = operator_action_servicepb.McpLinkageStatus_MCP_LINKAGE_STATUS_EXPIRED
	default:
		v.Status = operator_action_servicepb.McpLinkageStatus_MCP_LINKAGE_STATUS_LINKED
	}
	// A failure still being retried is shown too: the token may lapse before it clears. The table's CHECK sets the
	// action and the error together.
	if action != nil && row.failureError != nil {
		v.RefreshFailure = &operator_action_servicepb.McpRefreshFailure{
			Action: refreshActions[*action], Error: *row.failureError, Attempts: *row.failures, RetryAt: timestamp(row.retryAt),
		}
	}
	return v, nil
}

func timestamp(t *time.Time) *timestamppb.Timestamp {
	if t == nil {
		return nil
	}
	return timestamppb.New(*t)
}

// Disconnect discards the server's token and answers with its now unlinked linkage, which requests the configured
// scopes again.
func (a *Authority) Disconnect(ctx context.Context, serverID string) (*operator_action_servicepb.McpServerLinkage, error) {
	server, err := a.server(serverID)
	if err != nil {
		return nil, err
	}
	scopes, err := scopesJSON(server.GetScopes())
	if err != nil {
		return nil, err
	}
	var views []*operator_action_servicepb.McpServerLinkage
	err = a.transaction(ctx, func(tx *sql.Tx) error {
		if err := sqlcdb.New(tx).SetScopes(ctx, serverID, scopes); err != nil {
			return err
		}
		// The linkage's token_state_id is set NULL by its foreign key.
		if err := sqlcdb.New(tx).DeleteToken(ctx, serverID); err != nil {
			return err
		}
		if err := notify(ctx, tx); err != nil {
			return err
		}
		views, _, err = a.views(ctx, tx, []string{serverID})
		return err
	})
	if err != nil {
		return nil, err
	}
	return views[0], nil
}

// RemoveUnconfigured deletes the linkages, tokens and flows of servers no longer configured. With none configured it
// keeps everything, as the Python service does.
func (a *Authority) RemoveUnconfigured(ctx context.Context) error {
	if len(a.servers) == 0 {
		return nil
	}
	configured := slices.Collect(maps.Keys(a.servers))
	return a.transaction(ctx, func(tx *sql.Tx) error {
		q := sqlcdb.New(tx)
		if err := q.PruneFlows(ctx, configured); err != nil {
			return err
		}
		links, err := q.PruneLinks(ctx, configured)
		if err != nil {
			return err
		}
		tokens, err := q.PruneTokens(ctx, configured)
		if err != nil {
			return err
		}
		if links+tokens == 0 {
			return nil
		}
		return notify(ctx, tx)
	})
}
