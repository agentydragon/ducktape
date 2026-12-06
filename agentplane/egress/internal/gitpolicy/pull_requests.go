package gitpolicy

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
)

const (
	DefaultGitHubAPIBaseURL = "https://api.github.com"
	maxPRBody               = 256 << 10
)

var repositoryName = regexp.MustCompile(`^[a-zA-Z0-9_.-]+/[a-zA-Z0-9_.-]+$`)

// PullRequestPolicy is the authorization for a single GitHub repository.
type PullRequestPolicy struct {
	APIBaseURL            string
	Repository            string
	Read                  bool
	CreateHeadRefs        []string
	EditOwn, CloseOwn     bool
	CredentialPrincipalID int64
}

// PullRequestAuthor looks up the GitHub account ID at an authorized PR detail URL.
// The caller must use the scoped credential and pinned upstream transport.
type PullRequestAuthor func(ctx context.Context, detailURL url.URL) (int64, error)

// AuthorizePullRequest checks the route and operation and returns the canonical JSON
// to forward for writes. Callers must forward that body rather than the original.
func (p PullRequestPolicy) AuthorizePullRequest(req *http.Request, lookup PullRequestAuthor) ([]byte, error) {
	base := p.APIBaseURL
	if base == "" {
		base = DefaultGitHubAPIBaseURL
	}
	u, err := url.Parse(base)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil ||
		u.Opaque != "" || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" ||
		!repositoryName.MatchString(p.Repository) {
		return nil, errors.New("invalid GitHub API configuration")
	}
	owner, repo, _ := strings.Cut(p.Repository, "/")
	if owner == "." || owner == ".." || repo == "." || repo == ".." {
		return nil, errors.New("invalid GitHub repository")
	}
	prefix := strings.TrimRight(u.EscapedPath(), "/") + "/repos/" + p.Repository + "/pulls"
	if req.URL.Scheme != "https" || !strings.EqualFold(req.URL.Host, u.Host) ||
		req.URL.User != nil || req.URL.Opaque != "" || req.URL.Fragment != "" {
		return nil, errors.New("request does not match GitHub API origin")
	}
	route := req.URL.EscapedPath()
	list := route == prefix
	detail := false
	if number, ok := strings.CutPrefix(route, prefix+"/"); ok {
		id, err := strconv.ParseInt(number, 10, 64)
		detail = err == nil && id > 0 && strconv.FormatInt(id, 10) == number
	}
	switch {
	case req.Method == http.MethodGet && (list || detail) && p.Read:
		if req.Body != nil && req.Body != http.NoBody {
			return nil, errors.New("unexpected body on pull request read")
		}
		return nil, nil
	case req.Method == http.MethodPost && list && len(p.CreateHeadRefs) > 0:
		fields, err := readPRFields(req)
		if err != nil {
			return nil, err
		}
		if err := p.checkCreate(fields, owner); err != nil {
			return nil, err
		}
		return json.Marshal(fields)
	case req.Method == http.MethodPatch && detail && (p.EditOwn || p.CloseOwn):
		fields, err := readPRFields(req)
		if err != nil {
			return nil, err
		}
		if err := p.checkUpdate(fields); err != nil {
			return nil, err
		}
		if lookup == nil || p.CredentialPrincipalID <= 0 {
			return nil, errors.New("pull request author verification unavailable")
		}
		target := *req.URL
		target.RawQuery, target.ForceQuery = "", false
		author, err := lookup(req.Context(), target)
		if err != nil || author != p.CredentialPrincipalID {
			return nil, errors.New("pull request author does not match credential principal")
		}
		return json.Marshal(fields)
	default:
		return nil, errors.New("GitHub API operation is not allowed")
	}
}

func readPRFields(req *http.Request) (map[string]any, error) {
	if req.Body == nil || req.Header.Get("Content-Encoding") != "" ||
		req.URL.RawQuery != "" || req.URL.ForceQuery {
		return nil, errors.New("unsupported pull request write")
	}
	raw, err := io.ReadAll(io.LimitReader(req.Body, maxPRBody+1))
	if err != nil {
		return nil, fmt.Errorf("read pull request body: %w", err)
	}
	if len(raw) > maxPRBody {
		return nil, errors.New("pull request body too large")
	}
	fields := map[string]any{}
	if err := json.Unmarshal(raw, &fields); err != nil || len(fields) == 0 {
		return nil, errors.New("expected a JSON object for pull request write")
	}
	return fields, nil
}

func (p PullRequestPolicy) checkCreate(fields map[string]any, owner string) error {
	for key, value := range fields {
		switch key {
		case "head", "base", "title", "body":
			if _, ok := value.(string); !ok {
				return errors.New("expected string pull request field")
			}
		case "draft", "maintainer_can_modify":
			if _, ok := value.(bool); !ok {
				return errors.New("expected boolean pull request field")
			}
		default:
			return errors.New("unsupported pull request create field")
		}
	}
	head, _ := fields["head"].(string)
	// Send only a bare branch name upstream. A qualified head with the same
	// owner is equivalent here; cross-repository heads are not supported.
	if qualifier, branch, ok := strings.Cut(head, ":"); ok {
		if !strings.EqualFold(qualifier, owner) {
			return errors.New("pull request head is not in the configured repository")
		}
		head = branch
	}
	base, _ := fields["base"].(string)
	if !ValidBranch("refs/heads/" + base) {
		return errors.New("invalid pull request base")
	}
	for _, pattern := range p.CreateHeadRefs {
		if MatchBranch(pattern, "refs/heads/"+head) {
			fields["head"] = head
			return nil
		}
	}
	return errors.New("pull request head ref is not allowed")
}

func (p PullRequestPolicy) checkUpdate(fields map[string]any) error {
	for key, value := range fields {
		v, ok := value.(string)
		if !ok {
			return errors.New("expected string pull request field")
		}
		switch key {
		case "state":
			if !p.CloseOwn || v != "closed" {
				return errors.New("pull request state change is not allowed")
			}
		case "title", "body", "base":
			if !p.EditOwn || key == "base" && !ValidBranch("refs/heads/"+v) {
				return errors.New("pull request metadata change is not allowed")
			}
		default:
			return errors.New("unsupported pull request update field")
		}
	}
	return nil
}
