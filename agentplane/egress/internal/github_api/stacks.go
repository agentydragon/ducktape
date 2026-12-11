package githubapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/agentydragon/ducktape/agentplane/egress/internal/gitref"
	"github.com/agentydragon/ducktape/agentplane/egress/internal/httpsendpoint"
	"golang.org/x/sync/errgroup"
)

const maxStackMembers = 100

type StackPolicy struct {
	Read, Create, Append, Unstack bool
	MemberPullRequests            *StackMemberSelector
}

type StackMemberSelector struct {
	Author   string
	HeadRefs []string
}

func (s StackPolicy) validate(principal int64) error {
	if !s.Read && !s.Create && !s.Append && !s.Unstack {
		return errors.New("stack policy needs at least one permission")
	}
	if s.Create || s.Append || s.Unstack {
		if s.MemberPullRequests == nil || principal <= 0 {
			return errors.New("stack writes require memberPullRequests and a credential principal ID")
		}
	}
	if selector := s.MemberPullRequests; selector != nil {
		if selector.Author != "credentialPrincipal" {
			return errors.New("unsupported stack member author selector")
		}
		if len(selector.HeadRefs) == 0 {
			return errors.New("stack member selector requires head ref patterns")
		}
		for _, pattern := range selector.HeadRefs {
			if !gitref.ValidPattern(pattern) {
				return errors.New("invalid stack head ref pattern")
			}
		}
	}
	return nil
}

// LookupJSON performs a credentialed GET through the admitted upstream transport.
// It must honor the context and support concurrent calls.
type LookupJSON func(context.Context, url.URL, any) error

type stackMembers struct {
	PullRequests []int64 `json:"pull_requests"`
}

type stackDetails struct {
	Number       int64 `json:"number"`
	PullRequests []struct {
		Number int64 `json:"number"`
	} `json:"pull_requests"`
}

type stackPR struct {
	Number    int64           `json:"number"`
	State     string          `json:"state"`
	Merged    bool            `json:"merged"`
	AutoMerge json.RawMessage `json:"auto_merge"`
	User      struct {
		ID int64 `json:"id"`
	} `json:"user"`
	Head struct {
		Ref  string `json:"ref"`
		Repo struct {
			FullName string `json:"full_name"`
		} `json:"repo"`
	} `json:"head"`
}

func positiveNumber(raw string) (int64, bool) {
	id, err := strconv.ParseInt(raw, 10, 64)
	return id, err == nil && id > 0 && strconv.FormatInt(id, 10) == raw
}

// Authorize checks either the PR or stack route. It returns canonical JSON for writes.
func (p PullRequestPolicy) Authorize(req *http.Request, lookup LookupJSON, stackPRLookupParallelism int) ([]byte, error) {
	root, err := p.Endpoint()
	if err != nil {
		return nil, err
	}
	if !httpsendpoint.MatchesOrigin(root, req.URL) {
		return nil, errors.New("request does not match GitHub API origin")
	}
	repoPath := strings.TrimRight(root.Path, "/") + "/repos/" + p.Repository
	if path := req.URL.EscapedPath(); path == repoPath+"/stacks" || strings.HasPrefix(path, repoPath+"/stacks/") {
		return p.authorizeStack(req, *root, repoPath, lookup, stackPRLookupParallelism)
	}
	var author PullRequestAuthor
	if lookup != nil {
		author = func(ctx context.Context, target url.URL) (int64, error) {
			var pr stackPR
			err := lookup(ctx, target, &pr)
			return pr.User.ID, err
		}
	}
	return p.AuthorizePullRequest(req, author)
}

func (p PullRequestPolicy) authorizeStack(req *http.Request, root url.URL, repoPath string, lookup LookupJSON, parallelism int) ([]byte, error) {
	if p.Stacks == nil {
		return nil, errors.New("stack operation not allowed")
	}
	prefix := repoPath + "/stacks"
	path := req.URL.EscapedPath()
	list := path == prefix
	var stackNumber int64
	var detail, appendRoute, unstack bool
	if suffix, ok := strings.CutPrefix(path, prefix+"/"); ok {
		number, operation, hasOperation := strings.Cut(suffix, "/")
		var valid bool
		stackNumber, valid = positiveNumber(number)
		detail = valid && !hasOperation
		appendRoute = valid && hasOperation && operation == "add"
		unstack = valid && hasOperation && operation == "unstack"
	}
	switch {
	case req.Method == http.MethodGet && (list || detail) && p.Stacks.Read:
		return nil, checkStackRead(req, list)
	case req.Method == http.MethodPost && unstack && p.Stacks.Unstack:
		if req.ContentLength != 0 || len(req.TransferEncoding) != 0 || req.URL.RawQuery != "" ||
			req.URL.ForceQuery || req.Header.Get("Content-Encoding") != "" {
			return nil, errors.New("unexpected body, query or encoding on unstack")
		}
		members, err := loadStackMembers(req.Context(), root, prefix, stackNumber, lookup)
		if err != nil {
			return nil, err
		}
		return nil, p.checkStackPRs(req.Context(), root, repoPath, members, lookup, false, 0, parallelism)
	case req.Method == http.MethodPost && (list && p.Stacks.Create || appendRoute && p.Stacks.Append):
		if lookup == nil {
			return nil, errors.New("stack ownership lookup unavailable")
		}
		fields, err := readPRFields(req)
		if err != nil {
			return nil, err
		}
		members, err := parseStackMembers(fields)
		if err != nil || list && len(members) < 2 {
			return nil, errors.New("invalid stack pull_requests")
		}
		toCheck := members
		existingCount := 0
		if appendRoute {
			current, err := loadStackMembers(req.Context(), root, prefix, stackNumber, lookup)
			if err != nil || len(current)+len(members) > maxStackMembers {
				return nil, errors.New("could not verify complete stack membership")
			}
			existingCount = len(current)
			toCheck = append(current, members...)
		}
		if err := p.checkStackPRs(req.Context(), root, repoPath, toCheck, lookup, true, existingCount, parallelism); err != nil {
			return nil, err
		}
		return json.Marshal(stackMembers{PullRequests: members})
	default:
		return nil, errors.New("stack operation not allowed")
	}
}

func loadStackMembers(ctx context.Context, target url.URL, prefix string, stackNumber int64, lookup LookupJSON) ([]int64, error) {
	if lookup == nil {
		return nil, errors.New("stack ownership lookup unavailable")
	}
	target.Path = prefix + "/" + strconv.FormatInt(stackNumber, 10)
	var current stackDetails
	if err := lookup(ctx, target, &current); err != nil || current.Number != stackNumber ||
		len(current.PullRequests) == 0 || len(current.PullRequests) > maxStackMembers {
		return nil, errors.New("could not verify complete stack membership")
	}
	members := make([]int64, 0, len(current.PullRequests))
	for _, pr := range current.PullRequests {
		members = append(members, pr.Number)
	}
	return members, nil
}

func checkStackRead(req *http.Request, list bool) error {
	if req.ContentLength != 0 || len(req.TransferEncoding) != 0 {
		return errors.New("unexpected body on stack read")
	}
	query, err := url.ParseQuery(req.URL.RawQuery)
	if err != nil {
		return errors.New("invalid stack query")
	}
	for key, values := range query {
		if !list || len(values) != 1 || key != "pull_request" && key != "per_page" && key != "page" {
			return errors.New("unsupported stack filter")
		}
		if _, ok := positiveNumber(values[0]); !ok {
			return errors.New("invalid stack filter")
		}
	}
	return nil
}

func parseStackMembers(fields map[string]any) ([]int64, error) {
	items, ok := fields["pull_requests"].([]any)
	if !ok || len(fields) != 1 || len(items) < 1 || len(items) > maxStackMembers {
		return nil, errors.New("invalid stack members")
	}
	numbers := make([]int64, 0, len(items))
	for _, item := range items {
		number, ok := item.(json.Number)
		if !ok {
			return nil, errors.New("stack PR number must be an integer")
		}
		id, valid := positiveNumber(string(number))
		if !valid {
			return nil, errors.New("invalid stack PR number")
		}
		numbers = append(numbers, id)
	}
	return numbers, nil
}

func (p PullRequestPolicy) checkStackPRs(ctx context.Context, root url.URL, repoPath string, members []int64, lookup LookupJSON, attaching bool, existingCount, parallelism int) error {
	if parallelism < 1 {
		return errors.New("stack PR lookup parallelism must be positive")
	}
	seen := make(map[int64]struct{}, len(members))
	for _, id := range members {
		if _, exists := seen[id]; exists || id <= 0 {
			return errors.New("invalid or duplicate stack member")
		}
		seen[id] = struct{}{}
	}
	group, lookupCtx := errgroup.WithContext(ctx)
	group.SetLimit(parallelism)
	for i, id := range members {
		if lookupCtx.Err() != nil {
			break
		}
		group.Go(func() error {
			// A slot may have opened after cancellation.
			if err := lookupCtx.Err(); err != nil {
				return err
			}
			target := root
			target.Path = repoPath + "/pulls/" + strconv.FormatInt(id, 10)
			return p.checkStackPR(lookupCtx, target, id, lookup, attaching, i < existingCount)
		})
	}
	if err := group.Wait(); err != nil {
		return err
	}
	return ctx.Err()
}

func (p PullRequestPolicy) checkStackPR(ctx context.Context, target url.URL, id int64, lookup LookupJSON, attaching, existing bool) error {
	var pr stackPR
	if err := lookup(ctx, target, &pr); err != nil || pr.Number != id ||
		pr.User.ID != p.CredentialPrincipalID || !strings.EqualFold(pr.Head.Repo.FullName, p.Repository) {
		return errors.New("stack member is not a PR owned by the credential in this repository")
	}
	if attaching && pr.State != "open" && !(existing && pr.State == "closed" && pr.Merged) {
		return errors.New("stack member is not open")
	}
	if attaching && len(pr.AutoMerge) > 0 && string(pr.AutoMerge) != "null" {
		return errors.New("stack member has auto-merge enabled")
	}
	for _, pattern := range p.Stacks.MemberPullRequests.HeadRefs {
		if gitref.MatchBranch(pattern, "refs/heads/"+pr.Head.Ref) {
			return nil
		}
	}
	return errors.New("stack member head is not permitted")
}
