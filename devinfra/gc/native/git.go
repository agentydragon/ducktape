package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"

	"github.com/prometheus/procfs"
)

type gitWorktree struct {
	path, tip, ref string
	locked, bare   bool
}

type gitBranch struct {
	ref, tip, symbolicTarget string
}

type gitSnapshot struct {
	path, remote, defaultRef, mainTip string
}

type gitRepository struct {
	gitSnapshot
	githubRepository string
	proofs           *gitProofCache
	events           chan<- gitEvent
	mergeBatch       *mergeProofBatch
}

func (r gitRepository) name() string {
	return strings.TrimPrefix(r.defaultRef, "refs/remotes/"+r.remote+"/")
}

func gitCommand(ctx context.Context, path string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, "git", append([]string{"-C", path}, args...)...)
	// Bind inspection and mutation to -C, even inside an inherited Git
	// hook environment that points at a different worktree or index.
	for _, entry := range os.Environ() {
		key, _, _ := strings.Cut(entry, "=")
		switch key {
		case "GIT_DIR", "GIT_WORK_TREE", "GIT_COMMON_DIR", "GIT_INDEX_FILE",
			"GIT_OBJECT_DIRECTORY", "GIT_ALTERNATE_OBJECT_DIRECTORIES", "GIT_PREFIX":
			continue
		default:
			cmd.Env = append(cmd.Env, entry)
		}
	}
	cmd.Env = append(cmd.Env, "GIT_OPTIONAL_LOCKS=0", "GIT_NO_LAZY_FETCH=1", "GIT_TERMINAL_PROMPT=0")
	return cmd
}

func gitOutput(cmd *exec.Cmd) (string, error) {
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return string(out), fmt.Errorf("git %s: %w: %s", cmd.Args[3], err, strings.TrimSpace(stderr.String()))
	}
	return string(out), nil
}

func (r gitRepository) read(ctx context.Context, args ...string) (string, error) {
	return gitOutput(gitCommand(ctx, r.path, args...))
}

func (r gitRepository) change(ctx context.Context, args ...string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	// A started Git mutation owns its repository metadata until it exits.
	// Isolate it from both cancellation and the foreground terminal's SIGINT.
	cmd := gitCommand(context.WithoutCancel(ctx), r.path, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	_, err := gitOutput(cmd)
	return err
}

func openGitRepository(ctx context.Context, path string) (gitRepository, error) {
	return openGitRepositoryWithRemote(ctx, path, "origin")
}

func openGitRepositoryWithRemote(ctx context.Context, path, remote string) (gitRepository, error) {
	repo := gitRepository{gitSnapshot: gitSnapshot{path: path, remote: remote}}
	prefix := "refs/remotes/" + remote + "/"
	ref, err := repo.read(ctx, "symbolic-ref", prefix+"HEAD")
	if err != nil {
		return repo, fmt.Errorf("cannot determine the default branch from %s/HEAD: %w", remote, err)
	}
	if !strings.HasPrefix(ref, prefix) {
		return repo, fmt.Errorf("cannot determine the default branch from %s/HEAD", remote)
	}
	repo.defaultRef = strings.TrimSpace(ref)
	tip, err := repo.read(ctx, "rev-parse", "--verify", repo.defaultRef+"^{commit}")
	if err != nil {
		return repo, err
	}
	repo.mainTip = strings.TrimSpace(tip)
	repo.proofs = &gitProofCache{patches: make(map[string]*patchBatch)}
	return repo, nil
}

func (r gitRepository) worktrees(ctx context.Context) ([]gitWorktree, error) {
	raw, err := r.read(ctx, "worktree", "list", "--porcelain", "-z")
	if err != nil {
		return nil, err
	}
	var result []gitWorktree
	var tree gitWorktree
	for _, field := range strings.Split(raw, "\x00") {
		key, value, _ := strings.Cut(field, " ")
		switch key {
		case "worktree":
			tree.path = value
		case "HEAD":
			tree.tip = value
		case "branch":
			tree.ref = value
		case "locked":
			tree.locked = true
		case "bare":
			tree.bare = true
		case "":
			if tree.path != "" {
				result = append(result, tree)
				tree = gitWorktree{}
			}
		}
	}
	if len(result) == 0 {
		return nil, errors.New("git returned no worktrees")
	}
	return result, nil
}

func (r gitRepository) branches(ctx context.Context) ([]gitBranch, error) {
	return r.refs(ctx, "refs/heads/")
}

func (r gitRepository) refs(ctx context.Context, prefix ...string) ([]gitBranch, error) {
	cmd := gitCommand(ctx, r.path, append([]string{
		"for-each-ref", "--sort=refname", "--format=%(refname)%00%(objectname)%00%(symref)",
	}, prefix...)...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	output, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("git for-each-ref: %w: %s", err, strings.TrimSpace(stderr.String()))
	}
	// Git can warn and omit broken refs while still exiting successfully.
	if stderr.Len() != 0 {
		return nil, fmt.Errorf("git for-each-ref: %s", strings.TrimSpace(stderr.String()))
	}
	if len(output) == 0 {
		return nil, nil
	}
	if output[len(output)-1] != '\n' {
		return nil, errors.New("git for-each-ref returned an incomplete record")
	}
	var branches []gitBranch
	for line := range strings.SplitSeq(string(output[:len(output)-1]), "\n") {
		ref, rest, _ := strings.Cut(line, "\x00")
		tip, target, ok := strings.Cut(rest, "\x00")
		if !ok || ref == "" || tip == "" || strings.Contains(target, "\x00") {
			return nil, fmt.Errorf("git for-each-ref returned a malformed record: %q", line)
		}
		branches = append(branches, gitBranch{ref: ref, tip: tip, symbolicTarget: target})
	}
	return branches, nil
}

func (r gitRepository) isAncestor(ctx context.Context, tip, ancestorOf string) bool {
	if tip == "" || ancestorOf == "" {
		return false
	}
	_, err := r.read(ctx, "merge-base", "--is-ancestor", tip, ancestorOf)
	return err == nil
}

func (r gitRepository) landed(ctx context.Context, tip string, prs []pullRequest) string {
	if r.isAncestor(ctx, tip, r.mainTip) {
		return "commit is in the default branch"
	}
	return r.landedAfterAncestry(ctx, tip, prs)
}

func (r gitRepository) landedAfterAncestry(ctx context.Context, tip string, prs []pullRequest) string {
	if tip == "" {
		return ""
	}
	if reason := r.mergedPRLanding(ctx, tip, r.name(), prs); reason != "" {
		return reason
	}
	if r.sameTreeAfterMerge(ctx, tip) {
		return "merging the tip would leave the default branch tree unchanged"
	}
	if r.patchesLanded(ctx, tip) {
		return "all patches have equivalents on the default branch"
	}
	return ""
}

func (r gitRepository) mergedPRLanding(ctx context.Context, tip, base string, prs []pullRequest) string {
	for _, pr := range prs {
		if pr.State == "MERGED" && pr.Base == base && r.isAncestor(ctx, tip, pr.Head) {
			return fmt.Sprintf("merged PR #%d covers this tip", pr.Number)
		}
	}
	return ""
}

func (r gitRepository) patchesLanded(ctx context.Context, tip string) bool {
	branchRange := r.mainTip + ".." + tip
	history, err := r.read(ctx, "rev-list", "--parents", branchRange)
	if err != nil || history == "" {
		return false
	}
	var commits []string
	for _, entry := range strings.Split(strings.TrimSuffix(history, "\n"), "\n") {
		fields := strings.Fields(entry)
		// Patch IDs omit merge commits, which can contain unique resolutions.
		if len(fields) == 0 || len(fields) > 2 {
			return false
		}
		commits = append(commits, fields[0])
	}
	branchIDs, err := r.patchIDs(ctx, commits)
	if err != nil || len(branchIDs) != len(commits) {
		return false
	}
	upstreamHistory, err := r.read(ctx, "rev-list", "--no-merges", tip+".."+r.mainTip)
	if err != nil {
		return false
	}
	upstreamIDs, err := r.patchIDs(ctx, strings.Fields(upstreamHistory))
	if err != nil {
		return false
	}
	upstream := make(map[string][]string, len(branchIDs))
	for _, id := range branchIDs {
		upstream[id] = nil
	}
	for commit, id := range upstreamIDs {
		if _, wanted := upstream[id]; wanted {
			upstream[id] = append(upstream[id], commit)
		}
	}
	pathCommits := append([]string(nil), commits...)
	for _, matches := range upstream {
		if len(matches) == 0 {
			return false
		}
		pathCommits = append(pathCommits, matches...)
	}
	paths, err := r.patchPaths(ctx, pathCommits)
	if err != nil {
		return false
	}
	for _, commit := range commits {
		matched := false
		for _, upstreamCommit := range upstream[branchIDs[commit]] {
			if paths[upstreamCommit] == paths[commit] {
				matched = true
				break
			}
		}
		if !matched {
			return false
		}
	}
	return true
}

type worktreeUse struct {
	active map[string]int
	mounts []string
}

func worktreeUsage(ctx context.Context, trees []gitWorktree) (worktreeUse, error) {
	use := worktreeUse{active: map[string]int{}}
	paths := map[string]bool{}
	for _, tree := range trees {
		paths[tree.path] = true
	}
	proc, err := procfs.NewDefaultFS()
	if err != nil {
		return use, err
	}
	mounts, err := proc.GetMounts()
	if err != nil {
		return use, err
	}
	for _, mount := range mounts {
		use.mounts = append(use.mounts, mountEscapes.Replace(mount.MountPoint))
	}
	processes, err := proc.AllProcs()
	if err != nil {
		return use, err
	}
	for _, process := range processes {
		if err := ctx.Err(); err != nil {
			return use, err
		}
		path, err := process.Cwd()
		if err != nil || !filepath.IsAbs(path) {
			continue
		}
		for {
			if paths[path] {
				use.active[path] = process.PID
			}
			parent := filepath.Dir(path)
			if parent == path {
				break
			}
			path = parent
		}
	}
	return use, nil
}

func (u worktreeUse) blocks(tree gitWorktree) string {
	if tree.locked {
		return "Git worktree is locked"
	}
	if u.active[tree.path] != 0 {
		return fmt.Sprintf("used by process %d", u.active[tree.path])
	}
	for _, mount := range u.mounts {
		if within(mount, tree.path) {
			return "worktree contains a mount at " + mount
		}
	}
	return ""
}

func (r gitRepository) defaultUnchanged(ctx context.Context) bool {
	fresh, err := openGitRepositoryWithRemote(ctx, r.path, r.remote)
	return err == nil && fresh.defaultRef == r.defaultRef && fresh.mainTip == r.mainTip
}

func checkWorktreePath(path string) (exists bool, err error) {
	stat, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil // Git can remove the stale registration.
	}
	if err != nil || !stat.IsDir() {
		return false, errors.New("worktree path is not an accessible directory")
	}
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil || resolved != path {
		return false, errors.New("worktree path changed or uses a symlink")
	}
	return true, nil
}

const worktreeIndexFlagsReason = "worktree has assume-unchanged or skip-worktree index entries"

var gitOperationMarkers = []struct {
	path, reason string
}{
	{"rebase-merge", "rebase in progress"},
	{"rebase-apply", "rebase or git am in progress"},
	{"MERGE_HEAD", "merge in progress"},
	{"CHERRY_PICK_HEAD", "cherry-pick in progress"},
	{"REVERT_HEAD", "revert in progress"},
	{"sequencer", "sequencer operation in progress"},
	{"BISECT_LOG", "bisect in progress"},
	{"BISECT_START", "bisect in progress"},
}

func gitOperationInProgress(ctx context.Context, path string) (string, error) {
	output, err := gitOutput(gitCommand(ctx, path, "rev-parse", "--absolute-git-dir"))
	if err != nil {
		return "", fmt.Errorf("cannot locate the worktree's Git directory: %w", err)
	}
	gitDir := strings.TrimSuffix(output, "\n")
	if !filepath.IsAbs(gitDir) {
		return "", errors.New("Git returned a non-absolute worktree Git directory")
	}
	// Git keeps these operation markers in each worktree's private admin
	// directory, which --absolute-git-dir resolves for the selected checkout.
	for _, marker := range gitOperationMarkers {
		if _, err := os.Lstat(filepath.Join(gitDir, marker.path)); err == nil {
			return marker.reason, nil
		} else if !errors.Is(err, os.ErrNotExist) {
			return "", fmt.Errorf("cannot inspect Git operation state %q: %w", marker.path, err)
		}
	}
	return "", nil
}

func hasWorktreeIndexFlags(ctx context.Context, path string) (bool, error) {
	entries, err := gitOutput(gitCommand(ctx, path, "ls-files", "-v", "-z"))
	if err != nil {
		return false, fmt.Errorf("cannot inspect worktree index flags: %w", err)
	}
	// TODO: If these flags occur in worktrees we want to prune, consider
	// checking the flagged paths directly for edits hidden from git status.
	for entry := range strings.SplitSeq(entries, "\x00") {
		if entry == "" {
			continue
		}
		tag := entry[0]
		if tag == 'S' || ('a' <= tag && tag <= 'z') {
			return true, nil
		}
	}
	return false, nil
}

func (r gitRepository) removeWorktree(ctx context.Context, tree gitWorktree) error {
	if !r.defaultUnchanged(ctx) {
		return gitSkip("default branch changed since inspection")
	}
	trees, err := r.worktrees(ctx)
	if err != nil {
		return err
	}
	for i, fresh := range trees {
		if fresh == tree && i > 0 && !fresh.bare {
			use, err := worktreeUsage(ctx, []gitWorktree{fresh})
			if err != nil {
				return err
			}
			if reason := use.blocks(fresh); reason != "" {
				return gitSkip(reason)
			}
			exists, err := checkWorktreePath(tree.path)
			if err != nil {
				return gitSkip(err.Error())
			}
			if exists {
				flagged, err := hasWorktreeIndexFlags(ctx, tree.path)
				if err != nil {
					return err
				}
				if flagged {
					return gitSkip(worktreeIndexFlagsReason)
				}
				operation, err := gitOperationInProgress(ctx, tree.path)
				if err != nil {
					return err
				}
				if operation != "" {
					return gitSkip(operation)
				}
			}
			return r.change(ctx, "worktree", "remove", "--", tree.path)
		}
	}
	return gitSkip("worktree registration, branch, or tip changed since inspection")
}

func (r gitRepository) removeBranch(ctx context.Context, branch gitBranch) error {
	if !r.defaultUnchanged(ctx) {
		return gitSkip("default branch changed since inspection")
	}
	trees, err := r.worktrees(ctx)
	if err != nil {
		return err
	}
	for _, tree := range trees {
		if tree.ref == branch.ref {
			return gitSkip(fmt.Sprintf("branch is checked out at %q", tree.path))
		}
	}
	refs, err := r.refs(ctx, branch.ref)
	if err != nil || branch.symbolicTarget != "" || !slices.Contains(refs, branch) {
		return gitSkip("branch ref or tip changed since inspection")
	}
	// The expected old object ID rejects concurrent tip changes. Git does not
	// guard the ref kind or worktree checkouts here, so cleanup requires an idle repo.
	if err := r.change(ctx, "update-ref", "--no-deref", "-d", branch.ref, branch.tip); err != nil {
		return err
	}

	// Finish the branch removal by dropping its tracking configuration.
	// The ref cannot be restored over a concurrently recreated branch.
	cleanupCtx := context.WithoutCancel(ctx)
	section := "branch." + strings.TrimPrefix(branch.ref, "refs/heads/")
	_, err = r.read(cleanupCtx, "config", "--local", "--get-regexp", "^"+regexp.QuoteMeta(section)+`\.`)
	var exit *exec.ExitError
	if errors.As(err, &exit) && exit.ExitCode() == 1 {
		return nil
	}
	if err == nil {
		err = r.change(cleanupCtx, "config", "--local", "--remove-section", section)
	}
	if err != nil {
		return gitRemovalWarning("branch removed but could not remove its configuration: " + err.Error())
	}
	return nil
}
