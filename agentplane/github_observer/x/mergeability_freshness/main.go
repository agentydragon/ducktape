package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/google/go-github/v93/github"
)

const refPrefix = "refs/heads/"

const query = `query ($owner: String!, $repo: String!, $number: Int!) {
  repository(owner: $owner, name: $repo) {
    pullRequest(number: $number) {
      mergeable mergeStateStatus baseRefOid headRefOid
      baseRef { target { oid } }
      potentialMergeCommit { oid parents(first: 2) { totalCount nodes { oid } } }
    }
  }
  rateLimit { cost remaining }
}`

type fixture struct {
	Case      string `json:"case"`
	Arm       string `json:"arm"`
	Trial     int    `json:"trial"`
	PR        int    `json:"pr"`
	Base      string `json:"base_branch"`
	Head      string `json:"head_branch"`
	OldBase   string `json:"old_base"`
	NewBase   string `json:"new_base"`
	HeadSHA   string `json:"head_sha"`
	Title     string `json:"title,omitempty"`
	created   bool
	baseline  bool
	first     map[string]float64
	counts    map[string]int
	cost      int
	remaining *int
}

type reading struct {
	Result      string   `json:"mergeable"`
	State       string   `json:"merge_state"`
	Base        string   `json:"pr_base"`
	BaseRef     string   `json:"base_ref_target,omitempty"`
	Head        string   `json:"pr_head"`
	TestMerge   string   `json:"test_merge"`
	Parents     []string `json:"parents"`
	ParentCount int      `json:"parent_count"`
	Requests    int      `json:"requests"`
	Cost        *int     `json:"graphql_cost,omitempty"`
	Remaining   *int     `json:"graphql_remaining,omitempty"`
	UpdatedAt   string   `json:"updated_at,omitempty"`
}

type runner struct {
	owner, repo, token, dir, id string
	rest                        *github.Client
	http                        *http.Client
	log                         *json.Encoder
	fixtures                    []*fixture
	advanced                    time.Time
}

func (r *runner) git(ctx context.Context, input string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = r.dir
	// No hooks, inherited credentials, or terminal prompts in this disposable repository.
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0", "GIT_ASKPASS="+filepath.Join(r.dir, "git-askpass-fixture"),
		"GITHUB_FIXTURE_USER="+r.owner,
		"GIT_AUTHOR_NAME=Mergeability fixture", "GIT_AUTHOR_EMAIL=mergeability-fixture@example.invalid",
		"GIT_COMMITTER_NAME=Mergeability fixture", "GIT_COMMITTER_EMAIL=mergeability-fixture@example.invalid",
		"GIT_CONFIG_COUNT=2", "GIT_CONFIG_KEY_0=credential.helper", "GIT_CONFIG_VALUE_0=",
		"GIT_CONFIG_KEY_1=core.hooksPath", "GIT_CONFIG_VALUE_1=/dev/null")
	cmd.Stdin = strings.NewReader(input)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("git %s: %w: %s", args[0], err, strings.TrimSpace(string(out)))
	}
	return strings.TrimSpace(string(out)), nil
}

func (r *runner) commit(ctx context.Context, message, parent string, files ...[2]string) (string, error) {
	var entries strings.Builder
	for _, file := range files {
		blob, err := r.git(ctx, file[1], "hash-object", "-w", "--stdin")
		if err != nil {
			return "", err
		}
		fmt.Fprintf(&entries, "100644 blob %s\t%s\n", blob, file[0])
	}
	tree, err := r.git(ctx, entries.String(), "mktree")
	if err != nil {
		return "", err
	}
	args := []string{"commit-tree", tree, "-m", message}
	if parent != "" {
		args = append(args, "-p", parent)
	}
	return r.git(ctx, "", args...)
}

func (r *runner) prepare(ctx context.Context, f *fixture) error {
	prefix := fmt.Sprintf("acceptance/mergeability-freshness-%s-%s-%s-%d", r.id, f.Case, f.Arm, f.Trial)
	f.Base, f.Head = prefix+"-base", prefix+"-head"
	original := [2]string{"shared.txt", prefix + " original\n"}
	oldBaseFile := [2]string{"base.txt", prefix + " baseline\n"}
	conflicting := original
	conflicting[1] = prefix + " conflicting edit\n"
	oldShared, newShared := original, original
	switch f.Case {
	case "conflict":
		newShared = conflicting
	case "conflict-cleared":
		oldShared = conflicting
	}
	headEdit := [2]string{"shared.txt", prefix + " head edit\n"}
	baseEdit := [2]string{"base.txt", prefix + " advanced base\n"}
	common, err := r.commit(ctx, prefix, "", original)
	if err != nil {
		return err
	}
	if f.OldBase, err = r.commit(ctx, "Old base", common, oldShared, oldBaseFile); err != nil {
		return err
	}
	if f.HeadSHA, err = r.commit(ctx, "Fixed head", common, headEdit); err != nil {
		return err
	}
	f.NewBase, err = r.commit(ctx, "Base-only advance", f.OldBase, newShared, baseEdit)
	return err
}

func (r *runner) emit(v any) error { return r.log.Encode(v) }

func (r *runner) push(ctx context.Context, advance bool) error {
	args := []string{"push", "--atomic"}
	var refspecs []string
	for _, f := range r.fixtures {
		base, head := refPrefix+f.Base, refPrefix+f.Head
		if advance {
			args = append(args, "--force-with-lease="+base+":"+f.OldBase)
			refspecs = append(refspecs, f.NewBase+":"+base)
		} else {
			args = append(args, "--force-with-lease="+base+":", "--force-with-lease="+head+":")
			refspecs = append(refspecs, f.OldBase+":"+base, f.HeadSHA+":"+head)
		}
	}
	_, err := r.git(ctx, "", append(append(args, "origin"), refspecs...)...)
	return err
}

func (r *runner) open(ctx context.Context, f *fixture) error {
	pr, _, err := r.rest.PullRequests.Create(ctx, r.owner, r.repo, github.CreatePullRequest{
		Title: github.Ptr("Disposable mergeability experiment: " + f.Base),
		Head:  f.Head, Base: f.Base, Draft: github.Ptr(true),
		Body: github.Ptr("Synthetic orphan branches; this fixture will be closed without merging."),
	})
	if err != nil {
		return fmt.Errorf("create fork PR for %s: %w", f.Head, err)
	}
	f.PR, f.Title = pr.GetNumber(), pr.GetTitle()
	return r.emit(map[string]any{"event": "fixture", "fixture": f})
}

func (r *runner) readREST(ctx context.Context, f *fixture, edit bool) (reading, error) {
	s := reading{Requests: 1}
	var p *github.PullRequest
	var err error
	if edit {
		if f.Title == "" {
			return s, fmt.Errorf("PR #%d has no recorded title", f.PR)
		}
		p, _, err = r.rest.PullRequests.Edit(ctx, r.owner, r.repo, f.PR, &github.PullRequest{Title: github.Ptr(f.Title)})
	} else {
		p, _, err = r.rest.PullRequests.Get(ctx, r.owner, r.repo, f.PR)
	}
	if err != nil {
		return s, err
	}
	if p.GetTitle() != f.Title {
		return s, fmt.Errorf("PR #%d title changed outside the experiment", f.PR)
	}
	if p.UpdatedAt != nil {
		s.UpdatedAt = p.UpdatedAt.Time.Format(time.RFC3339Nano)
	}
	s.Base, s.Head, s.TestMerge = p.GetBase().GetSHA(), p.GetHead().GetSHA(), p.GetMergeCommitSHA()
	s.State = p.GetMergeableState()
	switch {
	case p.Mergeable == nil:
		s.Result = "UNKNOWN"
	case *p.Mergeable:
		s.Result = "MERGEABLE"
	default:
		s.Result = "CONFLICTING"
	}
	if s.Result == "MERGEABLE" && s.TestMerge != "" && (!edit || s.Base == f.NewBase) {
		s.Requests++
		commit, _, err := r.rest.Git.GetCommit(ctx, r.owner, r.repo, s.TestMerge)
		var ghErr *github.ErrorResponse
		if errors.As(err, &ghErr) && ghErr.Response.StatusCode == http.StatusNotFound {
			return s, nil // GitHub can retire the merge object between those reads.
		}
		if err != nil {
			return s, err
		}
		for _, parent := range commit.Parents {
			s.Parents = append(s.Parents, parent.GetSHA())
		}
		s.ParentCount = len(s.Parents)
	}
	return s, nil
}

func (r *runner) readGraphQL(ctx context.Context, f *fixture) (reading, error) {
	s := reading{Requests: 1}
	payload, err := json.Marshal(map[string]any{
		"query": query, "variables": map[string]any{"owner": r.owner, "repo": r.repo, "number": f.PR},
	})
	if err != nil {
		return s, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://api.github.com/graphql", bytes.NewReader(payload))
	if err != nil {
		return s, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+r.token)
	resp, err := r.http.Do(req)
	if err != nil {
		return s, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return s, err
	}
	var reply struct {
		Errors json.RawMessage
		Data   struct {
			RateLimit  *struct{ Cost, Remaining int }
			Repository struct {
				PullRequest *struct {
					Mergeable, MergeStateStatus, BaseRefOid, HeadRefOid string
					BaseRef                                             *struct{ Target *struct{ Oid string } }
					PotentialMergeCommit                                *struct {
						Oid     string
						Parents struct {
							TotalCount int
							Nodes      []struct{ Oid string }
						}
					}
				}
			}
		}
	}
	if resp.StatusCode != http.StatusOK {
		return s, fmt.Errorf("GraphQL HTTP %d: %s", resp.StatusCode, body)
	}
	if err := json.Unmarshal(body, &reply); err != nil {
		return s, err
	}
	if limit := reply.Data.RateLimit; limit != nil {
		s.Cost, s.Remaining = &limit.Cost, &limit.Remaining
	}
	if len(reply.Errors) != 0 {
		return s, fmt.Errorf("GraphQL errors: %s", reply.Errors)
	}
	p := reply.Data.Repository.PullRequest
	if p == nil {
		return s, fmt.Errorf("GraphQL returned no pull request for #%d", f.PR)
	}
	s.Result, s.State, s.Base, s.Head = p.Mergeable, p.MergeStateStatus, p.BaseRefOid, p.HeadRefOid
	if p.BaseRef != nil && p.BaseRef.Target != nil {
		s.BaseRef = p.BaseRef.Target.Oid
	}
	if merge := p.PotentialMergeCommit; merge != nil {
		s.TestMerge, s.ParentCount = merge.Oid, merge.Parents.TotalCount
		for _, parent := range merge.Parents.Nodes {
			s.Parents = append(s.Parents, parent.Oid)
		}
	}
	return s, nil
}

func (s reading) provesPositive(base, head string) bool {
	return s.Result == "MERGEABLE" && s.Head == head && s.TestMerge != "" &&
		s.ParentCount == 2 && len(s.Parents) == 2 &&
		((s.Parents[0] == base && s.Parents[1] == head) ||
			(s.Parents[1] == base && s.Parents[0] == head))
}

func (s reading) classification(base, head string) string {
	if s.Base != base || s.Head != head {
		return "refs_not_current"
	}
	if s.provesPositive(base, head) {
		return "verified_positive"
	}
	if s.Result == "CONFLICTING" {
		return "reported_negative"
	}
	return "unverified"
}

func (r *runner) observe(ctx context.Context, f *fixture, method string, baseline bool) error {
	base := f.NewBase
	phase := "poll"
	if baseline {
		base, phase = f.OldBase, "baseline"
	}
	started := time.Now()
	var s reading
	var err error
	api := "rest"
	switch method {
	case "graphql":
		api = "graphql"
		s, err = r.readGraphQL(ctx, f)
	case "patch":
		s, err = r.readREST(ctx, f, true)
	default:
		s, err = r.readREST(ctx, f, false)
	}
	finished := time.Now()
	class := s.classification(base, f.HeadSHA)
	parentProof := s.provesPositive(base, f.HeadSHA)
	entry := map[string]any{
		"event": "read", "phase": phase, "pr": f.PR, "api": api, "operation": method, "started_utc": started.UTC(),
		"finished_utc": finished.UTC(), "expected_base": base, "expected_head": f.HeadSHA,
		"class": class, "parent_proof": parentProof, "reading": s,
	}
	if !baseline {
		elapsed := finished.Sub(r.advanced).Seconds()
		entry["elapsed_seconds"] = elapsed
		entry["start_elapsed_seconds"] = started.Sub(r.advanced).Seconds()
		if _, ok := f.first[method+"_"+class]; !ok {
			f.first[method+"_"+class] = elapsed
		}
		if key := method + "_parent_proof"; parentProof {
			if _, seen := f.first[key]; !seen {
				f.first[key] = elapsed
			}
		}
	}
	f.counts[phase+"_"+method] += s.Requests
	entry["cumulative_requests"] = f.counts[phase+"_"+method]
	if s.Cost != nil {
		f.cost += *s.Cost
		f.remaining = s.Remaining
	}
	if err != nil {
		entry["error"] = redactToken(err.Error())
	}
	logErr := r.emit(entry)
	if baseline {
		f.baseline = class == "verified_positive"
		if f.Case == "conflict-cleared" {
			f.baseline = class == "reported_negative"
		}
	}
	return errors.Join(err, logErr)
}

func waitUntil(ctx context.Context, deadline time.Time) error {
	t := time.NewTimer(time.Until(deadline))
	defer t.Stop()
	select {
	case <-t.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (f *fixture) pollMethod() string {
	if f.Arm == "graphql" {
		return "graphql"
	}
	return "rest"
}

func (r *runner) recordTimeline(ctx context.Context, f *fixture) error {
	opts := github.ListOptions{PerPage: 100}
	for {
		items, response, err := r.rest.Issues.ListIssueTimeline(ctx, r.owner, r.repo, f.PR, &opts)
		if err != nil {
			return fmt.Errorf("timeline for PR #%d: %w", f.PR, err)
		}
		var events []string
		for _, item := range items {
			events = append(events, item.GetEvent())
		}
		f.counts["timeline"]++
		if err := r.emit(map[string]any{"event": "timeline", "pr": f.PR, "events": events}); err != nil {
			return err
		}
		if response.NextPage == 0 {
			return nil
		}
		opts.Page = response.NextPage
	}
}

func (r *runner) run(ctx context.Context, interval, window, editInterval time.Duration) error {
	for _, f := range r.fixtures {
		if err := r.prepare(ctx, f); err != nil {
			return err
		}
		if err := r.emit(map[string]any{"event": "planned_fixture", "fixture": f}); err != nil {
			return err
		}
	}
	if err := r.push(ctx, false); err != nil {
		return err
	}
	for _, f := range r.fixtures {
		f.created = true
	}
	for _, f := range r.fixtures {
		if err := r.open(ctx, f); err != nil {
			return err
		}
	}
	baselineDeadline := time.Now().Add(window)
	for {
		pending := false
		for _, f := range r.fixtures {
			if f.Arm == "control" || f.baseline {
				continue
			}
			if err := r.observe(ctx, f, f.pollMethod(), true); err != nil {
				return err
			}
			pending = pending || !f.baseline
		}
		if !pending {
			break
		}
		if !time.Now().Before(baselineDeadline) {
			return errors.New("initial mergeability did not settle for all active arms")
		}
		if err := waitUntil(ctx, time.Now().Add(interval)); err != nil {
			return err
		}
	}

	started := time.Now()
	if err := r.push(ctx, true); err != nil {
		return err
	}
	r.advanced = time.Now()
	if err := r.emit(map[string]any{"event": "base_push", "started_utc": started.UTC(), "finished_utc": r.advanced.UTC()}); err != nil {
		return err
	}
	deadline := r.advanced.Add(window)
	nextPoll, nextEdit := r.advanced, deadline
	if editInterval > 0 {
		nextEdit = r.advanced
	}
	for minTime(nextPoll, nextEdit).Before(deadline) {
		next := minTime(nextPoll, nextEdit)
		if err := waitUntil(ctx, next); err != nil {
			return err
		}
		if !nextEdit.After(next) {
			for _, f := range r.fixtures {
				if f.Arm == "noop_edit" && time.Now().Before(deadline) {
					if err := r.observe(ctx, f, "patch", false); err != nil {
						return err
					}
				}
			}
			nextEdit = nextTick(nextEdit, editInterval)
		}
		if !nextPoll.After(next) {
			for _, f := range r.fixtures {
				if f.Arm != "control" && time.Now().Before(deadline) {
					if err := r.observe(ctx, f, f.pollMethod(), false); err != nil {
						return err
					}
				}
			}
			nextPoll = nextTick(nextPoll, interval)
		}
	}
	if err := waitUntil(ctx, deadline); err != nil {
		return err
	}
	for _, f := range r.fixtures {
		if f.Arm != "control" {
			continue
		}
		// Alternate ordering; the second control read can be affected by the first.
		apis := []string{"rest", "graphql"}
		if editInterval > 0 {
			apis = []string{"rest"}
		} else if (f.Trial%2 == 0) != (f.Case == "conflict") {
			apis = []string{"graphql", "rest"}
		}
		for _, api := range apis {
			if err := r.observe(ctx, f, api, false); err != nil {
				return err
			}
		}
	}
	if editInterval > 0 {
		for _, f := range r.fixtures {
			if err := r.recordTimeline(ctx, f); err != nil {
				return err
			}
		}
	}
	return nil
}

func minTime(a, b time.Time) time.Time {
	if a.Before(b) {
		return a
	}
	return b
}

func nextTick(at time.Time, interval time.Duration) time.Time {
	// Skip missed ticks rather than sending a burst to catch up.
	for at = at.Add(interval); at.Before(time.Now()); at = at.Add(interval) {
	}
	return at
}

func (r *runner) refs(ctx context.Context) (map[string]string, error) {
	args := []string{
		"ls-remote", "--heads", "origin",
		"refs/heads/acceptance/mergeability-freshness-" + r.id + "-*",
	}
	out, err := r.git(ctx, "", args...)
	if err != nil {
		return nil, err
	}
	refs := make(map[string]string)
	for line := range strings.SplitSeq(out, "\n") {
		if sha, ref, ok := strings.Cut(line, "\t"); ok {
			refs[ref] = sha
		}
	}
	return refs, nil
}

func (r *runner) cleanup(ctx context.Context) error {
	var errs error
	for _, f := range r.fixtures {
		if f.PR == 0 && f.created {
			// Resolve an ambiguous create reply by its unique head. No experiment polling is active.
			list, _, err := r.rest.PullRequests.List(ctx, r.owner, r.repo, &github.PullRequestListOptions{
				State: "open", Head: r.owner + ":" + f.Head, Base: f.Base,
			})
			errs = errors.Join(errs, err)
			if len(list) == 1 {
				f.PR = list[0].GetNumber()
			}
		}
		if f.PR == 0 {
			continue
		}
		closed, _, err := r.rest.PullRequests.Edit(ctx, r.owner, r.repo, f.PR, &github.PullRequest{State: github.Ptr("closed")})
		if err == nil && (closed.GetState() != "closed" || closed.GetMerged()) {
			err = fmt.Errorf("PR #%d not verified closed and unmerged", f.PR)
		}
		errs = errors.Join(errs, err, r.emit(map[string]any{
			"event": "close", "pr": f.PR, "closed_unmerged": err == nil,
		}))
	}
	refs, err := r.refs(ctx)
	if err != nil {
		return errors.Join(errs, err)
	}
	args := []string{"push", "--atomic"}
	var deletions []string
	for _, f := range r.fixtures {
		for _, target := range []struct {
			ref  string
			want []string
		}{{refPrefix + f.Base, []string{f.OldBase, f.NewBase}}, {refPrefix + f.Head, []string{f.HeadSHA}}} {
			actual, exists := refs[target.ref]
			if !exists {
				continue
			}
			if actual == "" || (actual != target.want[0] && (len(target.want) != 2 || actual != target.want[1])) {
				errs = errors.Join(errs, fmt.Errorf("cleanup refused for changed ref %s", target.ref))
				continue
			}
			args = append(args, "--force-with-lease="+target.ref+":"+actual)
			deletions = append(deletions, ":"+target.ref)
		}
	}
	if len(deletions) > 0 {
		_, err := r.git(ctx, "", append(append(args, "origin"), deletions...)...)
		errs = errors.Join(errs, err)
	}
	remaining, err := r.refs(ctx)
	if err == nil && len(remaining) != 0 {
		err = fmt.Errorf("%d experiment refs remain", len(remaining))
	}
	return errors.Join(errs, err, r.emit(map[string]any{
		"event": "cleanup_verified", "remaining_refs": remaining, "success": errs == nil && err == nil,
	}))
}

func redactToken(message string) string {
	if token := os.Getenv("GITHUB_TOKEN"); token != "" {
		return strings.ReplaceAll(message, token, "[REDACTED]")
	}
	return message
}

func main() {
	if err := mainErr(); err != nil {
		fmt.Fprintln(os.Stderr, redactToken(err.Error()))
		os.Exit(1)
	}
}

func mainErr() error {
	repo := flag.String("repo", "agentydragon-agent/ducktape", "disposable GitHub fork (owner/name)")
	trials := flag.Int("trials", 3, "trials per case and arm")
	interval := flag.Duration("interval", 20*time.Second, "minimum sampling cadence")
	window := flag.Duration("window", 12*time.Minute, "period after the base push before the control reads")
	out := flag.String("out", "", "new JSONL path (required)")
	experiment := flag.String("experiment", "graphql", "graphql or noop_edit")
	patchInterval := flag.Duration("patch-interval", time.Minute, "interval between no-op title edits")
	observeWorkflows := flag.Bool("observe-fork-actions", false, "allow Actions on the scratch fork in noop_edit mode to study edit traces")
	flag.Parse()
	if *trials < 1 || *interval <= 0 || *window <= 0 || *out == "" {
		return errors.New("provide -out and positive -trials, -interval and -window")
	}
	var editInterval time.Duration
	cases, arms := []string{"conflict", "mergeable"}, []string{"rest", "graphql", "control"}
	switch *experiment {
	case "graphql":
		if *observeWorkflows {
			return errors.New("-observe-fork-actions requires -experiment=noop_edit")
		}
	case "noop_edit":
		if *patchInterval <= 0 {
			return errors.New("-patch-interval must be positive")
		}
		editInterval = *patchInterval
		cases, arms = []string{"conflict-cleared", "mergeable"}, []string{"rest", "noop_edit", "control"}
	default:
		return errors.New("-experiment must be graphql or noop_edit")
	}
	owner, name, found := strings.Cut(*repo, "/")
	if !found || owner == "" || name == "" || strings.ContainsAny(*repo, ":@?# \\") || strings.Count(*repo, "/") != 1 {
		return errors.New("repo must be owner/name")
	}
	token := os.Getenv("GITHUB_TOKEN")
	if token == "" {
		return errors.New("GITHUB_TOKEN is required")
	}
	httpClient := &http.Client{Timeout: 20 * time.Second}
	rest, err := github.NewClient(github.WithHTTPClient(httpClient), github.WithAuthToken(token))
	if err != nil {
		return err
	}
	r := &runner{owner: owner, repo: name, token: token, rest: rest, http: httpClient}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	repoInfo, _, err := r.rest.Repositories.Get(ctx, owner, name)
	if err != nil {
		return err
	}
	if !repoInfo.GetFork() || !repoInfo.GetPermissions().GetPush() {
		return fmt.Errorf("%s must be a fork with push permission", *repo)
	}
	req, err := rest.NewRequest(ctx, "GET", fmt.Sprintf("repos/%s/%s/actions/permissions", owner, name), nil)
	if err != nil {
		return err
	}
	var permissions struct{ Enabled *bool }
	if _, err := rest.Do(req, &permissions); err != nil {
		return fmt.Errorf("cannot verify that Actions is disabled in %s: %w", *repo, err)
	}
	if permissions.Enabled == nil || (*permissions.Enabled && !*observeWorkflows) {
		return fmt.Errorf("Actions must be disabled on scratch fork %s before creating fixtures", *repo)
	}
	random := make([]byte, 5)
	if _, err := rand.Read(random); err != nil {
		return err
	}
	r.id = hex.EncodeToString(random)
	log, err := os.OpenFile(*out, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer log.Close()
	r.log = json.NewEncoder(log)
	r.dir, err = os.MkdirTemp(filepath.Dir(*out), "mergeability-git-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(r.dir)
	if _, err := r.git(ctx, "", "init", "--quiet"); err != nil {
		return err
	}
	if _, err := r.git(ctx, "", "remote", "add", "origin", "https://github.com/"+*repo+".git"); err != nil {
		return err
	}
	// In Agentplane the placeholder is also a Git Basic password. Use an isolated helper
	// that takes the value from the environment; neither argv nor the remote URL carries it.
	helper := filepath.Join(r.dir, "git-askpass-fixture")
	if err := os.WriteFile(helper, []byte(`#!/bin/sh
case "$1" in
	*Username*) printf '%s\n' "$GITHUB_FIXTURE_USER" ;;
	*Password*) printf '%s\n' "$GITHUB_TOKEN" ;;
	*) exit 1 ;;
esac
`), 0o700); err != nil {
		return err
	}
	for i := 1; i <= *trials; i++ {
		for _, c := range cases {
			for _, arm := range arms {
				r.fixtures = append(r.fixtures, &fixture{
					Case: c, Arm: arm, Trial: i, first: make(map[string]float64), counts: make(map[string]int),
				})
			}
		}
	}
	if err := r.emit(map[string]any{"event": "run", "repo": *repo, "id": r.id, "experiment": *experiment, "patch_interval": editInterval.String(), "actions_enabled": *permissions.Enabled, "trials": *trials, "interval": interval.String(), "window": window.String()}); err != nil {
		return err
	}
	runErr := r.run(ctx, *interval, *window, editInterval)
	cleanupCtx, cancel := context.WithTimeout(context.Background(), 6*time.Minute)
	defer cancel()
	cleanupErr := r.cleanup(cleanupCtx)
	for _, f := range r.fixtures {
		summary := map[string]any{
			"event": "summary", "fixture": f, "request_counts": f.counts,
			"graphql_cost": f.cost, "graphql_remaining": f.remaining, "first_seconds": f.first, "baseline_established": f.baseline,
		}
		runErr = errors.Join(runErr, r.emit(summary), json.NewEncoder(os.Stdout).Encode(summary))
	}
	return errors.Join(runErr, cleanupErr, log.Sync())
}
