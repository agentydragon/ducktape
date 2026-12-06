package proxy

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/agentydragon/ducktape/agentplane/egress/internal/policy"
	"github.com/agentydragon/ducktape/agentplane/egress/resources"
	"github.com/google/go-github/v93/github"
)

// GitHub requires a User-Agent on the proxy's own author lookup.
const protocolUserAgent = "Agentplane-Egress"

// FeatureGates enable the corresponding protocol rule types.
type FeatureGates struct {
	GitSmartHTTP bool `mapstructure:"git_smart_http"`
	GitHubAPI    bool `mapstructure:"github_api"`
}

func (g FeatureGates) admits(rule *resources.Rule, authorTimeout time.Duration) bool {
	if rule.GitSmartHTTP != nil {
		return g.GitSmartHTTP
	}
	return g.GitHubAPI && rule.GitHubAPI != nil &&
		(!rule.GitHubAPI.EditOwn && !rule.GitHubAPI.CloseOwn || authorTimeout > 0)
}

// prepareProtocolRequest installs the only headers and body the protocol rule may forward. In particular
// an agent cannot send method overrides, cookies or additional auth alongside the
// installation token. The caller retains ownership of the original body.
func prepareProtocolRequest(req *http.Request, admitted policy.Allowed, transport http.RoundTripper, lookupTimeout time.Duration) error {
	if len(admitted.Rewrites) != 1 || admitted.BodyRewrite != nil || admitted.Impersonated != nil {
		return errors.New("protocol rule requires one Authorization credential")
	}
	rewrite := admitted.Rewrites[0]
	if !strings.EqualFold(rewrite.Header, "Authorization") || len(rewrite.Values) != 1 {
		return errors.New("invalid protocol authorization header")
	}
	auth := rewrite.Values[0]
	scheme, value, ok := strings.Cut(auth, " ")
	expected := "Basic"
	if admitted.ProtocolRule.GitHubAPI != nil {
		expected = "Bearer"
	}
	if !ok || value == "" || strings.ContainsAny(value, " \r\n\t,") || !strings.EqualFold(scheme, expected) {
		return errors.New("authorization scheme does not match protocol rule")
	}

	headers := make(http.Header)
	headers.Set("Authorization", auth)
	if userAgent := req.UserAgent(); userAgent != "" {
		headers.Set("User-Agent", userAgent)
	}
	if git := admitted.ProtocolRule.GitSmartHTTP; git != nil {
		body, err := git.Authorize(req, nil)
		if err != nil {
			return err
		}
		if body != nil {
			req.Body = &replayedBody{Reader: body, Closer: req.Body}
			headers.Set("Content-Type", req.Header.Get("Content-Type"))
		}
		if v := req.Header.Get("Git-Protocol"); v == "version=2" {
			headers.Set("Git-Protocol", v)
		}
	} else {
		body, err := admitted.ProtocolRule.GitHubAPI.AuthorizePullRequest(req, func(ctx context.Context, target url.URL) (int64, error) {
			return lookupPRAuthor(ctx, target, transport, auth, lookupTimeout)
		})
		if err != nil {
			return err
		}
		headers.Set("Accept", "application/vnd.github+json")
		if body != nil {
			req.Body = &replayedBody{Reader: bytes.NewReader(body), Closer: req.Body}
			req.ContentLength = int64(len(body))
			req.TransferEncoding = nil
			headers.Set("Content-Type", "application/json")
		}
	}
	req.Header, req.Trailer, req.GetBody = headers, nil, nil
	return nil
}

func lookupPRAuthor(ctx context.Context, target url.URL, transport http.RoundTripper, auth string, timeout time.Duration) (int64, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target.String(), nil)
	if err != nil {
		return 0, err
	}
	req.Header.Set("Authorization", auth)
	req.Header.Set("User-Agent", protocolUserAgent)
	req.Header.Set("Accept", "application/vnd.github+json")
	// RoundTrip uses the admission's TLS roots and pinned address and never follows redirects.
	resp, err := transport.RoundTrip(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return 0, errors.New("upstream PR lookup did not succeed")
	}
	const maxLookupBody = 1 << 20
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxLookupBody+1))
	if err != nil || len(body) > maxLookupBody {
		return 0, errors.New("upstream PR lookup response unavailable")
	}
	var pr github.PullRequest
	if err := json.Unmarshal(body, &pr); err != nil {
		return 0, err
	}
	return pr.GetUser().GetID(), nil
}
