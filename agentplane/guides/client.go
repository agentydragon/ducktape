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
)

const Index = "/index.md"

var (
	ErrUnknownGuide = errors.New("unknown guide")
	guidePath       = regexp.MustCompile(`^(/[a-z][a-z0-9_]*)+\.md$`)
)

// Guide is a Markdown page returned by the docs service.
type Guide struct {
	Path     string `json:"path"`
	Markdown string `json:"markdown"`
}

// Read fetches a literal docs path without following redirects or sending credentials.
func Read(ctx context.Context, base, path string) (Guide, error) {
	if !guidePath.MatchString(path) {
		return Guide{}, ErrUnknownGuide
	}
	u, err := url.Parse(base)
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return Guide{}, errors.New("invalid docs service URL")
	}
	u.Path = path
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
	return Guide{Path: path, Markdown: string(content)}, nil
}
