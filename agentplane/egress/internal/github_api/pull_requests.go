package githubapi

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"

	"github.com/agentydragon/ducktape/agentplane/egress/internal/gitref"
	"github.com/agentydragon/ducktape/agentplane/egress/internal/httpsendpoint"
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
	EditOwn               bool
	CloseOwn              bool
	CredentialPrincipalID int64
	Stacks                *StackPolicy
}

// Endpoint validates the repository and operations and returns the API root.
func (p PullRequestPolicy) Endpoint() (*url.URL, error) {
	base := p.APIBaseURL
	if base == "" {
		base = DefaultGitHubAPIBaseURL
	}
	u, err := httpsendpoint.Parse(base)
	if err != nil {
		return nil, err
	}
	owner, repo, _ := strings.Cut(p.Repository, "/")
	if !repositoryName.MatchString(p.Repository) || owner == "." || owner == ".." || repo == "." || repo == ".." {
		return nil, errors.New("invalid GitHub repository")
	}
	if !p.Read && len(p.CreateHeadRefs) == 0 && !p.EditOwn && !p.CloseOwn && p.Stacks == nil {
		return nil, errors.New("GitHub policy needs at least one permission")
	}
	if (p.EditOwn || p.CloseOwn) && p.CredentialPrincipalID <= 0 {
		return nil, errors.New("GitHub edits and closures need a positive credential principal ID")
	}
	for _, pattern := range p.CreateHeadRefs {
		if !gitref.ValidPattern(pattern) {
			return nil, errors.New("GitHub PR creation requires valid head ref patterns")
		}
	}
	if p.Stacks != nil {
		if err := p.Stacks.validate(p.CredentialPrincipalID); err != nil {
			return nil, err
		}
	}
	return u, nil
}

type AuthorizedRequest struct {
	Body  []byte
	Draft *DraftChange
}

type pullRequestDetails struct {
	Number int64  `json:"number"`
	NodeID string `json:"node_id"`
	User   struct {
		ID int64 `json:"id"`
	} `json:"user"`
	Base struct {
		Repo struct {
			FullName string `json:"full_name"`
		} `json:"repo"`
	} `json:"base"`
}

func (p PullRequestPolicy) authorizePullRequest(req *http.Request, root *url.URL, repoPath string, lookup LookupJSON) (AuthorizedRequest, error) {
	owner, _, _ := strings.Cut(p.Repository, "/")
	prefix := repoPath + "/pulls"
	route := req.URL.EscapedPath()
	list := route == prefix
	suffix, prRoute := strings.CutPrefix(route, prefix+"/")
	number, valid := positiveNumber(suffix)
	detail := prRoute && valid
	switch {
	case req.Method == http.MethodGet && (list || detail) && p.Read:
		if req.ContentLength != 0 || len(req.TransferEncoding) != 0 {
			return AuthorizedRequest{}, errors.New("unexpected body on pull request read")
		}
		query, err := url.ParseQuery(req.URL.RawQuery)
		if err != nil {
			return AuthorizedRequest{}, errors.New("invalid pull request query")
		}
		for key, values := range query {
			switch key {
			case "state", "head", "base", "sort", "direction", "per_page", "page":
				if !list || len(values) != 1 {
					return AuthorizedRequest{}, errors.New("invalid pull request filter")
				}
			default:
				return AuthorizedRequest{}, errors.New("unsupported pull request filter")
			}
		}
		return AuthorizedRequest{}, nil
	case req.Method == http.MethodPost && list && len(p.CreateHeadRefs) > 0:
		fields, err := readPRFields(req)
		if err != nil {
			return AuthorizedRequest{}, err
		}
		if err := p.checkCreate(fields, owner); err != nil {
			return AuthorizedRequest{}, err
		}
		body, err := json.Marshal(fields)
		return AuthorizedRequest{Body: body}, err
	case req.Method == http.MethodPatch && detail && (p.EditOwn || p.CloseOwn):
		fields, err := readPRFields(req)
		if err != nil {
			return AuthorizedRequest{}, err
		}
		draft, changingDraft := fields["draft"]
		wantDraft, isBool := draft.(bool)
		if changingDraft {
			if !p.EditOwn || len(fields) != 1 || !isBool {
				return AuthorizedRequest{}, errors.New("draft requires PR edit permission and a single boolean field")
			}
		} else if err := p.checkUpdate(fields); err != nil {
			return AuthorizedRequest{}, err
		}
		if lookup == nil || p.CredentialPrincipalID <= 0 {
			return AuthorizedRequest{}, errors.New("pull request author verification unavailable")
		}
		var pr pullRequestDetails
		if err := lookup(req.Context(), *req.URL, &pr); err != nil || pr.User.ID != p.CredentialPrincipalID {
			return AuthorizedRequest{}, errors.New("pull request author does not match credential principal")
		}
		if changingDraft {
			if pr.Number != number || !strings.EqualFold(pr.Base.Repo.FullName, p.Repository) || pr.NodeID == "" {
				return AuthorizedRequest{}, errors.New("could not verify pull request identity for draft change")
			}
			return draftMutation(*req.URL, root.Path, pr.NodeID, wantDraft)
		}
		body, err := json.Marshal(fields)
		return AuthorizedRequest{Body: body}, err
	default:
		return AuthorizedRequest{}, errors.New("GitHub API operation is not allowed")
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
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	if err := decoder.Decode(&fields); err != nil || len(fields) == 0 || decoder.Decode(new(any)) != io.EOF {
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
	if !gitref.ValidBranch("refs/heads/" + base) {
		return errors.New("invalid pull request base")
	}
	for _, pattern := range p.CreateHeadRefs {
		if gitref.MatchBranch(pattern, "refs/heads/"+head) {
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
			if !p.EditOwn || key == "base" && !gitref.ValidBranch("refs/heads/"+v) {
				return errors.New("pull request metadata change is not allowed")
			}
		default:
			return errors.New("unsupported pull request update field")
		}
	}
	return nil
}
