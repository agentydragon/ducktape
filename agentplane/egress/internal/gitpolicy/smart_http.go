package gitpolicy

import (
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
)

// SmartHTTPPolicy authorizes Git smart HTTP on one HTTPS clone URL.
type SmartHTTPPolicy struct {
	RepositoryURL string
	Fetch         bool
	Push          []PushPermission
}

// Authorize returns a validated request body, if any. For receive-pack the caller
// must forward the returned replay reader, and retain ownership of the original body.
func (p SmartHTTPPolicy) Authorize(req *http.Request, confirm ConfirmFastForward) (io.Reader, error) {
	u, err := url.Parse(p.RepositoryURL)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil ||
		u.Opaque != "" || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" ||
		strings.Trim(u.EscapedPath(), "/") == "" {
		return nil, errors.New("invalid Git repository URL")
	}
	if req.URL.Scheme != u.Scheme || !strings.EqualFold(req.URL.Host, u.Host) ||
		req.URL.User != nil || req.URL.Opaque != "" || req.URL.Fragment != "" {
		return nil, errors.New("request does not match Git repository origin")
	}
	prefix := strings.TrimRight(u.EscapedPath(), "/")
	route, ok := strings.CutPrefix(req.URL.EscapedPath(), prefix)
	if !ok {
		return nil, errors.New("request does not match Git repository")
	}
	switch {
	case req.Method == http.MethodGet && route == "/info/refs":
		if req.Body == nil || req.Body == http.NoBody {
			if (req.URL.RawQuery == "service=git-upload-pack" && p.Fetch) ||
				(req.URL.RawQuery == "service=git-receive-pack" && len(p.Push) > 0) {
				return nil, nil
			}
		}
	case req.Method == http.MethodPost && req.URL.RawQuery == "" && !req.URL.ForceQuery &&
		req.Body != nil && req.Header.Get("Content-Encoding") == "":
		switch {
		case route == "/git-upload-pack" && p.Fetch &&
			req.Header.Get("Content-Type") == "application/x-git-upload-pack-request":
			return req.Body, nil
		case route == "/git-receive-pack" && len(p.Push) > 0 &&
			req.Header.Get("Content-Type") == "application/x-git-receive-pack-request":
			return AuthorizeReceivePack(req.Context(), req.Body, p.Push, confirm)
		}
	}
	return nil, errors.New("Git smart HTTP operation is not allowed")
}
