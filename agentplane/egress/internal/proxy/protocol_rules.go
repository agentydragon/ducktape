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

	"github.com/agentydragon/ducktape/agentplane/egress/diagnostics"
	"github.com/agentydragon/ducktape/agentplane/egress/internal/decision"
	"github.com/agentydragon/ducktape/agentplane/egress/internal/git_smart_http"
	"github.com/agentydragon/ducktape/agentplane/egress/internal/github_api"
	"github.com/agentydragon/ducktape/agentplane/egress/internal/policy"
	"github.com/agentydragon/ducktape/agentplane/egress/resources"
)

// protocolRefusal exposes only fixed messages, not raw errors from the wire,
// credentials, or upstream lookups.
func protocolRefusal(err error) (decision.Reason, string) {
	switch err {
	case gitsmarthttp.ErrContentEncoding:
		return decision.ProtocolContentEncodingUnsupported, "Git fetch accepts no encoding or gzip; Git push must be uncompressed."
	case gitsmarthttp.ErrPushInvalidCommands:
		return decision.GitPushInvalidCommands, err.Error()
	case gitsmarthttp.ErrPushUnsupportedCapability:
		return decision.GitPushUnsupportedCapability, err.Error()
	case gitsmarthttp.ErrPushRefNotAllowed:
		return decision.GitPushRefNotAllowed, err.Error()
	case gitsmarthttp.ErrPushCreateNotAllowed, gitsmarthttp.ErrPushUpdateNotAllowed, gitsmarthttp.ErrPushDeleteNotAllowed:
		return decision.GitPushOperationNotAllowed, err.Error()
	case gitsmarthttp.ErrPushFastForwardUnverified:
		return decision.GitPushFastForwardUnverified, err.Error()
	default:
		return decision.ProtocolRuleForbidden, ""
	}
}

// GitHub CLI reads the message field from JSON HTTP errors.
func denyGitHubGraphQL(w http.ResponseWriter, refusal githubapi.GraphQLRefusal) {
	const docs = "https://github.com/agentydragon/ducktape/blob/devel/agentplane/egress/README.md#github-cli-draft-operations"
	w.Header().Set(diagnostics.Header, diagnostics.Encode(diagnostics.Refusal{
		Source: diagnostics.Egress, Reason: string(decision.ProtocolRuleForbidden),
	}))
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(http.StatusForbidden)
	_ = json.NewEncoder(w).Encode(struct {
		Message          string `json:"message"`
		DocumentationURL string `json:"documentation_url"`
	}{
		Message:          "Agentplane egress: " + refusal.Error() + " See " + docs,
		DocumentationURL: docs,
	})
}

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
		(authorTimeout > 0 ||
			!rule.GitHubAPI.EditOwn && !rule.GitHubAPI.CloseOwn &&
				(rule.GitHubAPI.Stacks == nil || !rule.GitHubAPI.Stacks.Create && !rule.GitHubAPI.Stacks.Append && !rule.GitHubAPI.Stacks.Unstack))
}

// prepareProtocolRequest installs the only headers and body the protocol rule may forward. In particular
// an agent cannot send method overrides, cookies or additional auth alongside the
// installation token. The caller retains ownership of the original body.
func prepareProtocolRequest(req *http.Request, admitted policy.Allowed, transport http.RoundTripper, lookupTimeout time.Duration, stackPRLookupParallelism int) error {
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
			// Authorize allows an encoding only for a gzip upload-pack body.
			if req.Header.Get("Content-Encoding") != "" {
				headers.Set("Content-Encoding", "gzip")
			}
		}
		if v := req.Header.Get("Git-Protocol"); v == "version=2" {
			headers.Set("Git-Protocol", v)
		}
	} else {
		lookupContext, cancel := context.WithTimeout(req.Context(), lookupTimeout)
		defer cancel()
		var body []byte
		var err error
		if len(admitted.GitHubGraphQL) != 0 {
			body, err = githubapi.AuthorizeGraphQL(req, admitted.ProtocolRule.Endpoint, admitted.GitHubGraphQL,
				func(target url.URL, query []byte, result any) error {
					return lookupGitHubJSON(lookupContext, target, transport, auth, query, result)
				})
		} else {
			body, err = admitted.ProtocolRule.GitHubAPI.Authorize(req.WithContext(lookupContext), func(ctx context.Context, target url.URL, result any) error {
				return lookupGitHubJSON(ctx, target, transport, auth, nil, result)
			}, stackPRLookupParallelism)
		}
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

func lookupGitHubJSON(ctx context.Context, target url.URL, transport http.RoundTripper, auth string, query []byte, result any) error {
	method := http.MethodGet
	var body io.Reader
	if query != nil {
		method, body = http.MethodPost, bytes.NewReader(query)
	}
	req, err := http.NewRequestWithContext(ctx, method, target.String(), body)
	if err != nil {
		return err
	}
	if query != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("Authorization", auth)
	req.Header.Set("User-Agent", protocolUserAgent)
	req.Header.Set("Accept", "application/vnd.github+json")
	// RoundTrip uses the admission's TLS roots and pinned address and never follows redirects.
	resp, err := transport.RoundTrip(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return errors.New("upstream GitHub lookup did not succeed")
	}
	const maxLookupBody = 1 << 20
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxLookupBody+1))
	if err != nil || len(raw) > maxLookupBody {
		return errors.New("upstream GitHub lookup response unavailable")
	}
	return json.Unmarshal(raw, result)
}
