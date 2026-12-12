// Package guides reads the shared Agentplane documentation service.
package guides

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
)

var (
	ErrUnknownGuide = errors.New("unknown guide")
	guideName       = regexp.MustCompile(`^[a-z][a-z0-9_]*(/[a-z][a-z0-9_]*)?$`)
)

// Guide is a Markdown page returned by the docs service.
type Guide struct {
	Name     string `json:"name"`
	Markdown string `json:"markdown"`
}

// Path maps a guide name to a static file, refusing paths, URLs and unknown families.
// Unqualified names other than indexes retain the existing Action guide names.
func Path(name string) (string, error) {
	if !guideName.MatchString(name) {
		return "", ErrUnknownGuide
	}
	switch name {
	case "index":
		return "/index.md", nil
	case "platform":
		return "/platform.md", nil
	case "actions", "egress", "notifications":
		return "/" + name + "/llms.txt", nil
	}
	parts := strings.Split(name, "/")
	if len(parts) == 1 {
		return "/actions/" + name + ".md", nil
	}
	if parts[0] != "actions" && parts[0] != "egress" && parts[0] != "notifications" {
		return "", ErrUnknownGuide
	}
	return "/" + name + ".md", nil
}

// Read fetches a page without following redirects or sending credentials.
func Read(ctx context.Context, base, name string) (Guide, error) {
	path, err := Path(name)
	if err != nil {
		return Guide{}, err
	}
	u, err := url.Parse(base)
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return Guide{}, errors.New("invalid docs service URL")
	}
	u.Path = strings.TrimRight(u.Path, "/") + path
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return Guide{}, err
	}
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Do(req)
	if err != nil {
		return Guide{}, fmt.Errorf("docs service: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return Guide{}, ErrUnknownGuide
	}
	if resp.StatusCode != http.StatusOK {
		return Guide{}, fmt.Errorf("docs service returned HTTP %d", resp.StatusCode)
	}
	const maxSize = 1 << 20
	content, err := io.ReadAll(io.LimitReader(resp.Body, maxSize+1))
	if err != nil {
		return Guide{}, fmt.Errorf("read guide: %w", err)
	}
	if len(content) > maxSize {
		return Guide{}, errors.New("guide exceeds size limit")
	}
	return Guide{Name: name, Markdown: string(content)}, nil
}
