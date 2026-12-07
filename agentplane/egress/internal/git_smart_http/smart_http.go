package gitsmarthttp

import (
	"bytes"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"

	"github.com/agentydragon/ducktape/agentplane/egress/internal/gitref"
	"github.com/agentydragon/ducktape/agentplane/egress/internal/httpsendpoint"
)

// ErrContentEncoding means the operation matched but its request encoding was not admitted.
var ErrContentEncoding = errors.New("unsupported Git smart HTTP request content encoding")

// SmartHTTPPolicy authorizes Git smart HTTP on one HTTPS clone URL.
type SmartHTTPPolicy struct {
	RepositoryURL string
	Fetch         bool
	Push          []PushPermission
}

// Endpoint validates the policy and returns its clone URL.
func (p SmartHTTPPolicy) Endpoint() (*url.URL, error) {
	u, err := httpsendpoint.Parse(p.RepositoryURL)
	if err != nil {
		return nil, err
	}
	if strings.Trim(u.Path, "/") == "" || !p.Fetch && len(p.Push) == 0 {
		return nil, errors.New("Git policy needs a repository path and at least one operation")
	}
	for _, rule := range p.Push {
		if !gitref.ValidPattern(rule.Refs) || !rule.Create && !rule.FastForward && !rule.ForcePush && !rule.Delete {
			return nil, errors.New("Git push permission needs a branch pattern and at least one operation")
		}
	}
	return u, nil
}

// Authorize returns a validated request body, if any. For receive-pack the caller
// must forward the returned replay reader, and retain ownership of the original body.
func (p SmartHTTPPolicy) Authorize(req *http.Request, confirm ConfirmFastForward) (io.Reader, error) {
	u, err := p.Endpoint()
	if err != nil {
		return nil, err
	}
	if !httpsendpoint.MatchesOrigin(u, req.URL) {
		return nil, errors.New("request does not match Git repository origin")
	}
	prefix := strings.TrimRight(u.EscapedPath(), "/")
	route, ok := strings.CutPrefix(req.URL.EscapedPath(), prefix)
	if !ok {
		return nil, errors.New("request does not match Git repository")
	}
	switch {
	case req.Method == http.MethodGet && route == "/info/refs":
		if req.ContentLength == 0 && len(req.TransferEncoding) == 0 {
			if (req.URL.RawQuery == "service=git-upload-pack" && p.Fetch) ||
				(req.URL.RawQuery == "service=git-receive-pack" && len(p.Push) > 0) {
				return nil, nil
			}
		}
	case req.Method == http.MethodPost && req.URL.RawQuery == "" && !req.URL.ForceQuery && req.Body != nil:
		encodings := req.Header.Values("Content-Encoding")
		switch {
		case route == "/git-upload-pack" && p.Fetch &&
			req.Header.Get("Content-Type") == "application/x-git-upload-pack-request":
			// Git can gzip fetch negotiation. The authorized upstream parses the body;
			// the proxy relays it unchanged and does not decompress it.
			if len(encodings) != 0 && (len(encodings) != 1 || !strings.EqualFold(encodings[0], "gzip")) {
				return nil, ErrContentEncoding
			}
			return req.Body, nil
		case route == "/git-receive-pack" && len(p.Push) > 0 &&
			req.Header.Get("Content-Type") == "application/x-git-receive-pack-request":
			if len(encodings) != 0 {
				return nil, ErrContentEncoding
			}
			// Stock Git sends exactly one flush pkt-line to probe the authenticated
			// receive-pack endpoint before streaming a large push. A fixed-length
			// probe cannot carry a ref command or any part of a pack.
			if req.ContentLength == 4 {
				var probe [4]byte
				if _, err := io.ReadFull(req.Body, probe[:]); err != nil || string(probe[:]) != "0000" {
					return nil, ErrPushInvalidCommands
				}
				if n, err := io.ReadFull(req.Body, make([]byte, 1)); n != 0 || err != io.EOF {
					return nil, ErrPushInvalidCommands
				}
				return bytes.NewReader(probe[:]), nil
			}
			return AuthorizeReceivePack(req.Context(), req.Body, p.Push, confirm)
		}
	}
	return nil, errors.New("Git smart HTTP operation is not allowed")
}
