package httpsendpoint

import (
	"errors"
	"net/url"
	"path"
	"strings"
)

// Parse validates a configured HTTPS endpoint.
func Parse(raw string) (*url.URL, error) {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil ||
		u.Opaque != "" || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" ||
		u.EscapedPath() != u.Path {
		return nil, errors.New("expected an HTTPS endpoint without credentials, encoded path, query or fragment")
	}
	if trimmed := strings.TrimSuffix(u.Path, "/"); trimmed != "" && path.Clean(trimmed) != trimmed {
		return nil, errors.New("HTTPS endpoint path is not canonical")
	}
	return u, nil
}

// MatchesOrigin checks the HTTPS authority; the operation handler checks the path.
func MatchesOrigin(endpoint, target *url.URL) bool {
	port := func(u *url.URL) string {
		if p := u.Port(); p != "" {
			return p
		}
		return "443"
	}
	return target.Scheme == "https" && strings.EqualFold(endpoint.Hostname(), target.Hostname()) &&
		port(endpoint) == port(target) && target.User == nil && target.Opaque == "" && target.Fragment == ""
}
