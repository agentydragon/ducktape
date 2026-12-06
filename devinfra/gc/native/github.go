package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"strings"
	"time"

	"github.com/cli/go-gh/v2/pkg/api"
	"golang.org/x/sync/errgroup"
)

type pullRequest struct {
	Number     int    `json:"number"`
	State      string `json:"state"`
	Head       string `json:"headRefOid"`
	Base       string `json:"baseRefName"`
	Repository struct {
		Name string `json:"nameWithOwner"`
	} `json:"headRepository"`
}

type pullRequestStatus struct {
	prs     []pullRequest
	unknown bool
}

type pullRequestBatch struct {
	refs    []string
	results map[string]pullRequestStatus
	err     error
}

type pullRequests func(context.Context, gitRepository, []string, chan<- pullRequestBatch)

type pullRequestGraphQL interface {
	DoWithContext(context.Context, string, map[string]interface{}, interface{}) error
}

type pullRequestConnection struct {
	Nodes    *[]pullRequest `json:"nodes"`
	PageInfo struct {
		HasNextPage *bool `json:"hasNextPage"`
	} `json:"pageInfo"`
}

type pullRequestQueryAlias struct {
	ref  string
	open bool
}

const githubHost = "github.com"

var githubRemote = regexp.MustCompile(`(?:^https?://github\.com/|^ssh://(?:git@)?github\.com/|^(?:git@)?github\.com:)([^/]+/[^/]+?)(?:\.git)?/?$`)

func lookupPullRequests(ctx context.Context, repo gitRepository, refs []string, results chan<- pullRequestBatch) {
	if len(refs) == 0 {
		return
	}
	slug, isGitHub, err := pullRequestRepositoryIdentity(ctx, repo)
	if err != nil {
		results <- unresolvedPullRequestBatch(refs, fmt.Errorf("GitHub PR lookup unavailable: %w", err))
		return
	}
	if !isGitHub {
		return
	}

	client, err := api.NewGraphQLClient(api.ClientOptions{
		Host:    githubHost,
		Timeout: 15 * time.Second,
	})
	if err != nil {
		results <- unresolvedPullRequestBatch(refs, fmt.Errorf("GitHub PR lookup unavailable: %w", err))
		return
	}
	fetchPullRequests(ctx, client, slug, refs, results)
}

func pullRequestRepositoryIdentity(ctx context.Context, repo gitRepository) (string, bool, error) {
	remote := repo.remote
	if remote == "" {
		remote = "origin"
	}
	remotes, err := repo.read(ctx, "remote")
	if err != nil {
		return "", false, fmt.Errorf("cannot inspect Git remotes: %w", err)
	}
	if !containsString(strings.Fields(remotes), remote) {
		if repo.githubRepository != "" {
			return "", false, fmt.Errorf("selected GitHub remote %q is missing", remote)
		}
		return "", false, nil
	}
	remoteURL, err := repo.read(ctx, "remote", "get-url", remote)
	if err != nil {
		return "", false, fmt.Errorf("cannot read %s URL: %w", remote, err)
	}
	remoteURL = strings.TrimSpace(remoteURL)
	if remoteURL == remote {
		configuredURL, err := repo.read(ctx, "config", "--get-all", "remote."+remote+".url")
		if err != nil || strings.TrimSpace(configuredURL) == "" {
			if err == nil {
				err = fmt.Errorf("remote.%s.url is empty", remote)
			}
			return "", false, fmt.Errorf("%s has no configured URL: %w", remote, err)
		}
	}
	slug, isGitHub := githubRepositoryIdentity(remoteURL)
	if !isGitHub {
		if repo.githubRepository != "" {
			return "", false, fmt.Errorf("selected GitHub remote %q no longer identifies %s", remote, repo.githubRepository)
		}
		return "", false, nil
	}
	if repo.githubRepository != "" && slug != repo.githubRepository {
		return "", false, fmt.Errorf("selected GitHub remote %q now identifies %s, expected %s", remote, slug, repo.githubRepository)
	}
	return slug, true, nil
}

func githubRepositoryIdentity(remote string) (string, bool) {
	var slug string
	if match := githubRemote.FindStringSubmatch(remote); len(match) != 0 {
		slug = match[1]
	} else if strings.HasPrefix(remote, "remote:") {
		host, path, ok := strings.Cut(strings.TrimPrefix(remote, "remote:"), "/")
		if !ok || !strings.EqualFold(host, githubHost) {
			return "", false
		}
		slug = path
	} else {
		return "", false
	}
	owner, name, ok := strings.Cut(slug, "/")
	if !ok || owner == "" || name == "" || strings.ContainsRune(name, '/') {
		return "", false
	}
	return strings.ToLower(owner + "/" + name), true
}

func containsString(values []string, match string) bool {
	for _, value := range values {
		if value == match {
			return true
		}
	}
	return false
}

func unresolvedPullRequestBatch(refs []string, err error) pullRequestBatch {
	checked := branchRefs(refs)
	results := make(map[string]pullRequestStatus, len(checked))
	for _, ref := range checked {
		results[ref] = pullRequestStatus{unknown: true}
	}
	return pullRequestBatch{refs: checked, results: results, err: err}
}

func branchRefs(refs []string) []string {
	seen := map[string]bool{}
	checked := make([]string, 0, len(refs))
	for _, ref := range refs {
		name := strings.TrimPrefix(ref, "refs/heads/")
		ref = "refs/heads/" + name
		if !seen[ref] {
			seen[ref] = true
			checked = append(checked, ref)
		}
	}
	return checked
}

func fetchPullRequests(ctx context.Context, client pullRequestGraphQL, slug string, refs []string, results chan<- pullRequestBatch) {
	checked := branchRefs(refs)
	branches := make([]string, 0, len(checked))
	for _, ref := range checked {
		branches = append(branches, strings.TrimPrefix(ref, "refs/heads/"))
	}

	const batchSize = 50
	var group errgroup.Group
	group.SetLimit(4)
	for first := 0; first < len(branches) && ctx.Err() == nil; first += batchSize {
		batch := branches[first:min(first+batchSize, len(branches))]
		group.Go(func() error {
			batchResults, err := fetchPRBatch(ctx, client, slug, batch)
			batchRefs := make([]string, 0, len(batch))
			for _, name := range batch {
				batchRefs = append(batchRefs, "refs/heads/"+name)
			}
			results <- pullRequestBatch{refs: batchRefs, results: batchResults, err: err}
			return nil
		})
	}
	_ = group.Wait()
}

func fetchPRBatch(ctx context.Context, client pullRequestGraphQL, slug string, names []string) (map[string]pullRequestStatus, error) {
	if err := ctx.Err(); err != nil {
		return unknownPullRequestStatuses(names), err
	}
	owner, repo, ok := strings.Cut(slug, "/")
	if !ok || owner == "" || repo == "" {
		return unknownPullRequestStatuses(names), fmt.Errorf("invalid GitHub repository slug %q", slug)
	}

	variables := map[string]interface{}{"owner": owner, "repo": repo}
	aliases := make(map[string]pullRequestQueryAlias, len(names)*2)
	var query strings.Builder
	query.WriteString("query($owner: String!, $repo: String!")
	for i, name := range names {
		fmt.Fprintf(&query, ", $head%d: String!", i)
		variables[fmt.Sprintf("head%d", i)] = name
	}
	query.WriteString(") { repository(owner: $owner, name: $repo) {")
	for i, name := range names {
		openAlias := fmt.Sprintf("open%d", i)
		mergedAlias := fmt.Sprintf("merged%d", i)
		ref := "refs/heads/" + name
		aliases[openAlias] = pullRequestQueryAlias{ref: ref, open: true}
		aliases[mergedAlias] = pullRequestQueryAlias{ref: ref}
		// One OPEN result is enough to protect the branch. Server-side filtering
		// and pageInfo let us distinguish a complete empty result from a fork
		// result that may hide a same-named PR from this repository.
		fmt.Fprintf(&query, `%s: pullRequests(headRefName: $head%d, states: [OPEN], first: 1) {
			nodes { number state headRefOid baseRefName headRepository { nameWithOwner } }
			pageInfo { hasNextPage }
		}`, openAlias, i)
		fmt.Fprintf(&query, `%s: pullRequests(headRefName: $head%d, states: [MERGED], first: 10, orderBy: {field: UPDATED_AT, direction: DESC}) {
			nodes { number state headRefOid baseRefName headRepository { nameWithOwner } }
		}`, mergedAlias, i)
	}
	query.WriteString("} }")

	var payload struct {
		Repository map[string]*pullRequestConnection `json:"repository"`
	}
	err := client.DoWithContext(ctx, query.String(), variables, &payload)
	statuses := make(map[string]pullRequestStatus, len(names))
	var incomplete error
	for i, name := range names {
		ref := "refs/heads/" + name
		status := pullRequestStatus{}
		openAlias := fmt.Sprintf("open%d", i)
		open, exists := payload.Repository[openAlias]
		if !exists || open == nil || open.Nodes == nil {
			status.unknown = true
			incomplete = errors.Join(incomplete, fmt.Errorf("missing OPEN pull request results for %s", ref))
		} else {
			status.prs = appendMatchingPullRequests(status.prs, *open.Nodes, slug)
			if len(status.prs) == 0 && (open.PageInfo.HasNextPage == nil || *open.PageInfo.HasNextPage) {
				// headRefName matches the branch name but does not constrain the
				// head repository. If the first result is from a fork, another page
				// could contain a same-named PR from this repository.
				status.unknown = true
			}
		}
		mergedAlias := fmt.Sprintf("merged%d", i)
		if merged, exists := payload.Repository[mergedAlias]; exists && merged != nil && merged.Nodes != nil {
			status.prs = appendMatchingPullRequests(status.prs, *merged.Nodes, slug)
		} else {
			incomplete = errors.Join(incomplete, fmt.Errorf("missing MERGED pull request results for %s", ref))
		}
		statuses[ref] = status
	}
	if err != nil {
		markUnknownOpenStatuses(statuses, aliases, err)
		slog.Debug("GitHub GraphQL query returned partial results", "error", err)
		return statuses, errors.Join(err, incomplete)
	}
	if incomplete != nil {
		return statuses, incomplete
	}
	return statuses, nil
}

func appendMatchingPullRequests(dst, pulls []pullRequest, slug string) []pullRequest {
	for _, pr := range pulls {
		if strings.EqualFold(pr.Repository.Name, slug) {
			dst = append(dst, pr)
		}
	}
	return dst
}

func unknownPullRequestStatuses(names []string) map[string]pullRequestStatus {
	results := make(map[string]pullRequestStatus, len(names))
	for _, name := range names {
		results["refs/heads/"+name] = pullRequestStatus{unknown: true}
	}
	return results
}

func markUnknownOpenStatuses(statuses map[string]pullRequestStatus, aliases map[string]pullRequestQueryAlias, err error) {
	var graphQLError *api.GraphQLError
	if !errors.As(err, &graphQLError) {
		for ref, status := range statuses {
			status.unknown = true
			statuses[ref] = status
		}
		return
	}

	for _, item := range graphQLError.Errors {
		if len(item.Path) < 2 || item.Path[0] != "repository" {
			markAllOpenStatusesUnknown(statuses)
			return
		}
		alias, ok := item.Path[1].(string)
		if !ok {
			markAllOpenStatusesUnknown(statuses)
			return
		}
		queryAlias, ok := aliases[alias]
		if !ok {
			markAllOpenStatusesUnknown(statuses)
			return
		}
		if queryAlias.open {
			status := statuses[queryAlias.ref]
			status.unknown = true
			statuses[queryAlias.ref] = status
		}
	}
}

func markAllOpenStatusesUnknown(statuses map[string]pullRequestStatus) {
	for ref, status := range statuses {
		status.unknown = true
		statuses[ref] = status
	}
}

func openPR(prs []pullRequest) int {
	for _, pr := range prs {
		if pr.State == "OPEN" {
			return pr.Number
		}
	}
	return 0
}
