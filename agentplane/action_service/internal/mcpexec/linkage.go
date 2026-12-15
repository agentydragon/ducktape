package mcpexec

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/agentydragon/ducktape/agentplane/action_service/internal/linkage"
)

// Linkages are the OAuth linkages operators made to MCP servers, which *linkage.Authority holds. Linking, refreshing
// and disconnecting an account are the linkage's, not the executor's.
type Linkages interface {
	// Token is what the linkage of the server serverID holds now; nil when no account is linked to it.
	Token(ctx context.Context, serverID string) (*linkage.Token, error)
}

// linkageToken returns the usable bearer or an operator-facing reason the linkage is unavailable.
func linkageToken(ctx context.Context, linkages Linkages, serverID string) (tokenValue, problem string, err error) {
	token, err := linkages.Token(ctx, serverID)
	switch {
	case err != nil:
		return "", "", err
	case token == nil || token.AccessToken == "":
		return "", "no account is linked", nil
	case token.RefreshFailure != nil && *token.RefreshFailure == linkage.RefreshReconnect:
		return "", "refreshing the token failed in a way retrying cannot fix; link the account again", nil
	case expired(token):
		return "", fmt.Sprintf("the access token expired at %s and has not been refreshed",
			token.ExpiresAt.UTC().Format("2006-01-02 15:04:05 MST")), nil
	}
	return token.AccessToken, "", nil
}

// requestToken is the token the server's linkage holds for a request sent now.
func requestToken(ctx context.Context, linkages Linkages, serverID string) (string, error) {
	token, problem, err := linkageToken(ctx, linkages, serverID)
	if err != nil {
		return "", err
	}
	if problem != "" {
		return "", errors.New(problem)
	}
	return token, nil
}

func expired(token *linkage.Token) bool {
	return token.ExpiresAt != nil && !token.ExpiresAt.After(time.Now())
}
