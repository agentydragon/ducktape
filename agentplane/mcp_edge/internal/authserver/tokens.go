package authserver

import (
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/agentydragon/ducktape/agentplane/mcp_edge/internal/sqlcdb"

	"github.com/google/uuid"
	"github.com/modelcontextprotocol/go-sdk/auth"
	"github.com/zitadel/oidc/v3/pkg/oidc"
	"github.com/zitadel/oidc/v3/pkg/op"

	"github.com/agentydragon/ducktape/agentplane/mcp_edge/internal/connections"
	"github.com/agentydragon/ducktape/agentplane/mcp_edge/internal/mcpserver"
)

const (
	// accessTokenLifetime is an access token's longest life; the operator's upstream session lapsing ends it sooner.
	accessTokenLifetime  = time.Hour
	refreshTokenLifetime = 30 * 24 * time.Hour
)

// What a refused token request is told: fixed sentences naming the check, never a value.
const (
	codeInvalid    = "The authorization code is unknown, expired, or was issued to another client; authorize a new connection."
	codeReplayed   = "The authorization code was already used; the tokens it issued are revoked."
	redirectDiffer = "redirect_uri differs from the authorization request's."
	grantInvalid   = "The Connection authorization grant is invalid; authorize a new connection."
	refreshReused  = "The refresh token was already used; the tokens of its authorization are revoked."
	upstreamLapsed = "The operator's upstream sign-in has lapsed; authorize a new connection."
)

// VerifyClient admits a public client: one that sends no secret or assertion.
func (s *Server) VerifyClient(ctx context.Context, r *op.Request[op.ClientCredentials]) (op.Client, error) {
	if r.Data.ClientSecret != "" || r.Data.ClientAssertion != "" {
		return nil, oidc.ErrInvalidClient().WithDescription("clients of this server are public: they send no secret or assertion")
	}
	c, err := s.client(ctx, r.Data.ClientID)
	if err != nil {
		return nil, err
	}
	return c, nil
}

// CodeExchange turns the authorization's consent into the active grant of its Connection and issues the grant's
// tokens, in one transaction. A code exchanged a second time revokes the grant, and so the tokens the first exchange
// issued.
func (s *Server) CodeExchange(ctx context.Context, r *op.ClientRequest[oidc.AccessTokenRequest]) (*op.Response, error) {
	if err := s.requireResource(r.Form["resource"]); err != nil {
		return nil, err
	}
	var response *op.Response
	// replayed is the refusal of a replay, which commits the revocation.
	var replayed error
	// activation is the Connection bind the transaction made; it ends once the transaction has.
	var activation *connections.Activation
	err := s.transaction(ctx, func(tx sqlcdb.Tx) error {
		hash := digest(r.Data.Code)
		code, err := tx.LockCode(ctx, &hash)
		switch {
		case errors.Is(err, sql.ErrNoRows):
			return oidc.ErrInvalidGrant().WithDescription(codeInvalid)
		case err != nil:
			return err
		case code.ClientID != r.Client.GetID():
			return oidc.ErrInvalidGrant().WithDescription(codeInvalid)
		case code.ExchangedAt != nil:
			replayed = oidc.ErrInvalidGrant().WithDescription(codeReplayed)
			return s.connections.RevokeGrant(ctx, tx, code.ID)
		case code.SignedInAt == nil || code.UpstreamExpiresAt == nil || time.Since(*code.SignedInAt) > codeLifetime:
			return oidc.ErrInvalidGrant().WithDescription(codeInvalid)
		case r.Data.RedirectURI != code.RedirectURI:
			return oidc.ErrInvalidGrant().WithDescription(redirectDiffer)
		}
		challenge := &oidc.CodeChallenge{Challenge: code.CodeChallenge, Method: oidc.CodeChallengeMethodS256}
		if err := op.AuthorizeCodeChallenge(r.Data.CodeVerifier, challenge); err != nil {
			return err
		}
		if activation, err = s.connections.Activate(ctx, tx, code.ID, s.approver); err != nil {
			return err
		}
		if err := tx.MarkExchanged(ctx, sqlcdb.MarkExchangedParams{ID: code.ID, ExchangedAt: new(time.Now())}); err != nil {
			return err
		}
		refreshable := code.UpstreamRefreshToken != nil && op.ValidateGrantType(r.Client, oidc.GrantTypeRefreshToken)
		response, err = issue(ctx, tx, code.ID, *code.UpstreamExpiresAt, refreshable)
		return err
	})
	activation.Finish(ctx, err == nil)
	switch {
	case err != nil:
		return nil, tokenError(err)
	case replayed != nil:
		return nil, replayed
	}
	return response, nil
}

// RefreshToken renews the operator's upstream session, which must still be the pinned operator's, and rotates the
// refresh token. A refresh token spent a second time revokes the grant.
func (s *Server) RefreshToken(ctx context.Context, r *op.ClientRequest[oidc.RefreshTokenRequest]) (*op.Response, error) {
	if err := s.requireResource(r.Form["resource"]); err != nil {
		return nil, err
	}
	var response *op.Response
	// reused is the refusal of a reuse, which commits the revocation.
	var reused error
	err := s.transaction(ctx, func(tx sqlcdb.Tx) error {
		hash := digest(r.Data.RefreshToken)
		refresh, err := tx.LockRefresh(ctx, hash)
		switch {
		case errors.Is(err, sql.ErrNoRows):
			return oidc.ErrInvalidGrant().WithDescription(grantInvalid)
		case err != nil:
			return err
		case refresh.ClientID != r.Client.GetID():
			return oidc.ErrInvalidGrant().WithDescription(grantInvalid)
		case refresh.RotatedAt != nil:
			reused = oidc.ErrInvalidGrant().WithDescription(refreshReused)
			return s.connections.RevokeGrant(ctx, tx, refresh.ID)
		case !refresh.ExpiresAt.After(time.Now()) || refresh.UpstreamRefreshToken == nil:
			return oidc.ErrInvalidGrant().WithDescription(grantInvalid)
		}
		if _, err := s.connections.ResolveGrant(ctx, tx, refresh.ID, s.issuer, refresh.ClientID); err != nil {
			return err
		}
		signedIn, err := s.upstream.renew(ctx, *refresh.UpstreamRefreshToken)
		switch {
		case errors.Is(err, errUpstreamDown):
			return err
		case errors.Is(err, errNotOperator):
			return oidc.ErrInvalidGrant().WithDescription(notOperator)
		case err != nil:
			return oidc.ErrInvalidGrant().WithDescription(upstreamUnverified).WithParent(err)
		}
		if err := tx.UpdateUpstream(ctx, sqlcdb.UpdateUpstreamParams{
			ID: refresh.ID, UpstreamExpiresAt: &signedIn.expiresAt, UpstreamRefreshToken: signedIn.refreshToken,
		}); err != nil {
			return err
		}
		if err := tx.MarkRotated(ctx, sqlcdb.MarkRotatedParams{TokenHash: hash, RotatedAt: new(time.Now())}); err != nil {
			return err
		}
		response, err = issue(ctx, tx, refresh.ID, signedIn.expiresAt, signedIn.refreshToken != nil)
		return err
	})
	switch {
	case err != nil:
		return nil, tokenError(err)
	case reused != nil:
		return nil, reused
	}
	return response, nil
}

// issue mints the authorization's access token, and a refresh token when refreshable. The access token lapses with
// the operator's upstream session at the latest.
func issue(ctx context.Context, tx sqlcdb.Tx, id uuid.UUID, upstreamExpiresAt time.Time, refreshable bool) (*op.Response, error) {
	now := time.Now()
	expiresAt := now.Add(accessTokenLifetime)
	if upstreamExpiresAt.Before(expiresAt) {
		expiresAt = upstreamExpiresAt
	}
	if !expiresAt.After(now) {
		return nil, oidc.ErrInvalidGrant().WithDescription(upstreamLapsed)
	}
	tokens := &oidc.AccessTokenResponse{
		AccessToken: rand.Text(), TokenType: oidc.BearerToken, ExpiresIn: uint64(expiresAt.Sub(now) / time.Second),
		Scope: oidc.SpaceDelimitedArray{scopeActions},
	}
	store := func(token, kind string, expiresAt time.Time) error {
		return tx.CreateToken(ctx, sqlcdb.CreateTokenParams{
			TokenHash: digest(token), AuthorizationID: id, Kind: kind, ExpiresAt: expiresAt,
		})
	}
	if err := store(tokens.AccessToken, "access", expiresAt); err != nil {
		return nil, err
	}
	if refreshable {
		tokens.RefreshToken = rand.Text()
		if err := store(tokens.RefreshToken, "refresh", now.Add(refreshTokenLifetime)); err != nil {
			return nil, err
		}
	}
	response := op.NewResponse(tokens)
	response.Header.Set("Cache-Control", "no-store")
	response.Header.Set("Pragma", "no-cache")
	return response, nil
}

// Revocation (RFC 7009) revokes the grant of a token the client holds. A token that is unknown, or another client's,
// is answered the same and revokes nothing.
func (s *Server) Revocation(ctx context.Context, r *op.ClientRequest[oidc.RevocationRequest]) (*op.Response, error) {
	err := s.transaction(ctx, func(tx sqlcdb.Tx) error {
		owner, err := tx.TokenOwner(ctx, digest(r.Data.Token))
		switch {
		case errors.Is(err, sql.ErrNoRows):
			return nil
		case err != nil:
			return err
		case owner.ClientID != r.Client.GetID():
			return nil
		}
		return s.connections.RevokeGrant(ctx, tx, owner.ID)
	})
	if err != nil {
		return nil, unavailable(err)
	}
	response := op.NewResponse(struct{}{})
	response.Header.Set("Cache-Control", "no-store")
	response.Header.Set("Pragma", "no-cache")
	return response, nil
}

// tokenError is the token endpoint's answer to err: an OAuth error as it is, a Connections refusal as invalid_grant,
// and anything else, a fault of the database or the upstream provider, as an outage.
func tokenError(err error) error {
	var oauthError *oidc.Error
	var refused connections.Refusal
	switch {
	case errors.As(err, &oauthError):
		return err
	case errors.As(err, &refused):
		return oidc.ErrInvalidGrant().WithDescription("%s", refused)
	default:
		return unavailable(err)
	}
}

// ConnectionTokenInfo is the live Connection authority behind an external MCP bearer.
type ConnectionTokenInfo struct {
	Grant     connections.ResolvedGrant
	ExpiresAt time.Time
}

// VerifyConnectionBearer resolves an unexpired access token to its current Connection, grant, and exact live Identity.
// A fault of the database or Identity API is wrapped in mcpserver.ErrAuthorityUnavailable.
func (s *Server) VerifyConnectionBearer(ctx context.Context, token string) (*ConnectionTokenInfo, error) {
	dbtx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, fmt.Errorf("%w: %w", mcpserver.ErrAuthorityUnavailable, err)
	}
	defer dbtx.Rollback()
	tx := s.queries.Bind(dbtx)
	access, err := tx.AccessToken(ctx, digest(token))
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return nil, auth.ErrInvalidToken
	case err != nil:
		return nil, fmt.Errorf("%w: %w", mcpserver.ErrAuthorityUnavailable, err)
	case !access.ExpiresAt.After(time.Now()):
		return nil, auth.ErrInvalidToken
	}
	grant, err := s.connections.ResolveGrant(ctx, tx, access.ID, s.issuer, access.ClientID)
	var refused connections.Refusal
	switch {
	case errors.As(err, &refused):
		return nil, fmt.Errorf("%w: %w", auth.ErrInvalidToken, err)
	case err != nil:
		return nil, fmt.Errorf("%w: %w", mcpserver.ErrAuthorityUnavailable, err)
	}
	return &ConnectionTokenInfo{Grant: grant, ExpiresAt: access.ExpiresAt}, nil
}

// VerifyBearer is /mcp's auth.TokenVerifier. Its user identifier is the bound Identity name, while the delegated
// Action calls use the typed ConnectionTokenInfo above rather than parsing an untyped string.
func (s *Server) VerifyBearer(ctx context.Context, token string, _ *http.Request) (*auth.TokenInfo, error) {
	info, err := s.VerifyConnectionBearer(ctx, token)
	if err != nil {
		return nil, err
	}
	return &auth.TokenInfo{
		UserID: info.Grant.Identity.Name, Expiration: info.ExpiresAt, Scopes: []string{scopeActions},
	}, nil
}
