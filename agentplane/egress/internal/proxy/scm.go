package proxy

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/agentydragon/ducktape/agentplane/egress/internal/gitpolicy"
	"github.com/agentydragon/ducktape/agentplane/egress/internal/policy"
	"github.com/google/go-github/v93/github"
)

// FeatureGates control whether a configured SCM scope can forward requests.
type FeatureGates struct {
	GitSmartHTTP bool `mapstructure:"git_smart_http"`
	GitHubAPI    bool `mapstructure:"github_api"`
}

// SCMScope restricts every use of one dedicated credential, even when its gate is off.
type SCMScope struct {
	Git    *gitpolicy.SmartHTTPPolicy   `mapstructure:"git_smart_http"`
	GitHub *gitpolicy.PullRequestPolicy `mapstructure:"github_api"`
}

type scmScope struct {
	SCMScope
	git, api *url.URL
}

func compileSCMScopes(scopes map[string]SCMScope) (map[string]scmScope, error) {
	result := make(map[string]scmScope, len(scopes))
	for name, scope := range scopes {
		if name == "" || scope.Git == nil && scope.GitHub == nil {
			return nil, errors.New("SCM credential scope needs a credential name and a route")
		}
		item := scmScope{SCMScope: scope}
		var err error
		if scope.Git != nil {
			item.git, err = scope.Git.Endpoint()
			if err != nil {
				return nil, fmt.Errorf("SCM credential %q Git scope: %w", name, err)
			}
			for _, push := range scope.Git.Push {
				if push.FastForward && !push.ForcePush {
					return nil, fmt.Errorf("SCM credential %q: fast-forward-only pushes need a verifier; this pilot supports create and force_push", name)
				}
			}
		}
		if scope.GitHub != nil {
			item.api, err = scope.GitHub.Endpoint()
			if err != nil {
				return nil, fmt.Errorf("SCM credential %q GitHub scope: %w", name, err)
			}
		}
		if item.git != nil && item.api != nil && gitpolicy.MatchesOrigin(item.git, item.api) {
			return nil, fmt.Errorf("SCM credential %q: Git and GitHub scopes sharing an origin need separate credentials", name)
		}
		result[name] = item
	}
	return result, nil
}

type scmProtocol int

const (
	scmDenied scmProtocol = iota
	scmGit
	scmGitHub
)

func (s scmScope) protocol(req *http.Request, gates FeatureGates) scmProtocol {
	switch {
	case gates.GitSmartHTTP && s.git != nil && gitpolicy.MatchesOrigin(s.git, req.URL):
		return scmGit
	case gates.GitHubAPI && s.api != nil && gitpolicy.MatchesOrigin(s.api, req.URL):
		return scmGitHub
	default:
		return scmDenied
	}
}

// prepare returns the only headers and body the SCM request may send. In particular
// an agent cannot send method overrides, cookies or additional auth alongside the
// installation token. The caller retains ownership of the original body.
func (s scmScope) prepare(req *http.Request, protocol scmProtocol, admitted policy.Allowed, transport http.RoundTripper, lookupTimeout time.Duration) error {
	if protocol == scmDenied ||
		len(admitted.Rewrites) != 1 || admitted.BodyRewrite != nil || admitted.Impersonated != nil {
		return errors.New("SCM requires one Authorization credential and an enabled route")
	}
	rewrite := admitted.Rewrites[0]
	if !strings.EqualFold(rewrite.Header, "Authorization") || len(rewrite.Values) != 1 {
		return errors.New("invalid SCM authorization header")
	}
	auth := rewrite.Values[0]
	scheme, value, ok := strings.Cut(auth, " ")
	expected := "Basic"
	if protocol == scmGitHub {
		expected = "Bearer"
	}
	if !ok || value == "" || strings.ContainsAny(value, " \r\n\t,") || !strings.EqualFold(scheme, expected) {
		return errors.New("SCM authorization scheme does not match route")
	}

	headers := make(http.Header)
	headers.Set("Authorization", auth)
	if protocol == scmGit {
		body, err := s.Git.Authorize(req, nil)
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
		body, err := s.GitHub.AuthorizePullRequest(req, func(ctx context.Context, target url.URL) (int64, error) {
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
