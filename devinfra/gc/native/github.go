package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/exec"
	"regexp"
	"sort"
	"strings"
	"time"

	"golang.org/x/sync/errgroup"
)

type pullRequest struct {
	Number     int
	State      string
	Head       string `json:"headRefOid"`
	Base       string `json:"baseRefName"`
	Repository struct {
		Name string `json:"nameWithOwner"`
	} `json:"headRepository"`
}

type pullRequestBatch struct {
	refs []string
	prs  map[string][]pullRequest
	err  error
}

type pullRequests func(context.Context, gitRepository, []string, chan<- pullRequestBatch)

var githubRemote = regexp.MustCompile(`(?:^https?://github\.com/|^ssh://(?:git@)?github\.com/|^(?:git@)?github\.com:)([^/]+/[^/]+?)(?:\.git)?/?$`)

func lookupPullRequests(ctx context.Context, repo gitRepository, refs []string, results chan<- pullRequestBatch) {
	origin, err := repo.read(ctx, "remote", "get-url", "origin")
	if err != nil || len(refs) == 0 {
		return
	}
	match := githubRemote.FindStringSubmatch(strings.TrimSpace(origin))
	if len(match) == 0 {
		return
	}
	token := os.Getenv("GITHUB_TOKEN")
	if token == "" {
		// Explicit host prevents reading credentials for another GH_HOST.
		out, err := exec.CommandContext(ctx, "gh", "auth", "token", "--hostname", "github.com").Output()
		if err != nil {
			results <- pullRequestBatch{err: errors.New("GitHub PR lookup unavailable: no token")}
			return
		}
		token = strings.TrimSpace(string(out))
	}
	fetchPullRequests(ctx, &http.Client{Timeout: 15 * time.Second}, "https://api.github.com/graphql", token, match[1], refs, results)
}

func fetchPullRequests(ctx context.Context, client *http.Client, endpoint, token, slug string, refs []string, results chan<- pullRequestBatch) {
	names := map[string]bool{}
	for _, ref := range refs {
		names[strings.TrimPrefix(ref, "refs/heads/")] = true
	}
	branches := make([]string, 0, len(names))
	for name := range names {
		branches = append(branches, name)
	}
	sort.Strings(branches)

	const batchSize = 50
	var group errgroup.Group
	group.SetLimit(4)
	for first := 0; first < len(branches) && ctx.Err() == nil; first += batchSize {
		batch := branches[first:min(first+batchSize, len(branches))]
		group.Go(func() error {
			pulls, err := fetchPRBatch(ctx, client, endpoint, token, slug, batch)
			checked := make([]string, 0, len(batch))
			for _, name := range batch {
				checked = append(checked, "refs/heads/"+name)
			}
			results <- pullRequestBatch{checked, pulls, err}
			return nil
		})
	}
	_ = group.Wait()
}

func fetchPRBatch(ctx context.Context, client *http.Client, endpoint, token, slug string, names []string) (map[string][]pullRequest, error) {
	owner, repo, _ := strings.Cut(slug, "/")
	var query strings.Builder
	fmt.Fprintf(&query, "query { repository(owner: %q, name: %q) {", owner, repo)
	for i, name := range names {
		fmt.Fprintf(&query, `b%d: pullRequests(headRefName: %q, states: [OPEN, MERGED], first: 10, orderBy: {field: UPDATED_AT, direction: DESC}) {
			nodes { number state headRefOid baseRefName headRepository { nameWithOwner } }
		}`, i, name)
	}
	query.WriteString("} }")
	body, err := json.Marshal(map[string]string{"query": query.String()})
	if err != nil {
		return nil, err
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	request.Header.Set("Authorization", "Bearer "+token)
	request.Header.Set("Content-Type", "application/json")
	response, err := client.Do(request)
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("GitHub PR lookup: HTTP %d", response.StatusCode)
	}
	var payload struct {
		Data struct {
			Repository map[string]struct{ Nodes []pullRequest }
		}
		Errors []json.RawMessage
	}
	if err := json.NewDecoder(response.Body).Decode(&payload); err != nil {
		return nil, err
	}
	result := map[string][]pullRequest{}
	for i, name := range names {
		for _, pr := range payload.Data.Repository[fmt.Sprintf("b%d", i)].Nodes {
			if strings.EqualFold(pr.Repository.Name, slug) {
				ref := "refs/heads/" + name
				result[ref] = append(result[ref], pr)
			}
		}
	}
	if len(payload.Errors) != 0 {
		slog.Debug("GitHub GraphQL query returned partial results", "count", len(payload.Errors))
		return result, errors.New("GitHub PR lookup returned partial results")
	}
	return result, nil
}

func openPR(prs []pullRequest) int {
	for _, pr := range prs {
		if pr.State == "OPEN" {
			return pr.Number
		}
	}
	return 0
}
