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
	"strconv"
	"strings"
	"syscall"

	"github.com/prometheus/procfs"
)

type gitWorktree struct {
	path, tip, ref string
	locked, bare   bool
}

type gitBranch struct {
	ref, tip string
}

type gitRepository struct {
	path, remote, defaultRef, mainTip string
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
	repo := gitRepository{path: path, remote: remote}
	prefix := "refs/remotes/" + remote + "/"
	ref, err := repo.read(ctx, "symbolic-ref", prefix+"HEAD")
	if err != nil || !strings.HasPrefix(ref, prefix) {
		return repo, fmt.Errorf("cannot determine the default branch from %s/HEAD", remote)
	}
	repo.defaultRef = strings.TrimSpace(ref)
	tip, err := repo.read(ctx, "rev-parse", "--verify", repo.defaultRef+"^{commit}")
	if err != nil {
		return repo, err
	}
	repo.mainTip = strings.TrimSpace(tip)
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
	raw, err := r.read(ctx, append([]string{"for-each-ref", "--sort=refname", "--format=%(refname)%00%(objectname)"}, prefix...)...)
	if err != nil {
		return nil, err
	}
	var branches []gitBranch
	for _, line := range strings.Split(strings.TrimSuffix(raw, "\n"), "\n") {
		if ref, tip, ok := strings.Cut(line, "\x00"); ok {
			branches = append(branches, gitBranch{ref: ref, tip: tip})
		}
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
	if tip == "" {
		return ""
	}
	if r.isAncestor(ctx, tip, r.mainTip) {
		return "commit is in the default branch"
	}
	for _, pr := range prs {
		if pr.State == "MERGED" && pr.Base == r.name() && r.isAncestor(ctx, tip, pr.Head) {
			return fmt.Sprintf("merged PR #%d covers this tip", pr.Number)
		}
	}
	if r.sameTreeAfterMerge(ctx, tip) {
		return "merging the tip would leave the default branch tree unchanged"
	}
	if r.patchesLanded(ctx, tip) {
		return "all patches have equivalents on the default branch"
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
	branchIDs, err := r.patchIDs(ctx, branchRange)
	if err != nil || len(branchIDs) != len(commits) {
		return false
	}
	upstreamIDs, err := r.patchIDs(ctx, tip+".."+r.mainTip)
	if err != nil {
		return false
	}
	upstream := make(map[string][]string)
	for commit, id := range upstreamIDs {
		upstream[id] = append(upstream[id], commit)
	}
	// Git's patch-ID parser can omit a path header between consecutive
	// binary diffs. Check paths too so edits in different files stay distinct.
	paths := func(commit string) (string, error) {
		return r.read(ctx, "-c", "core.quotePath=true", "diff-tree", "--root", "--no-commit-id",
			"--name-only", "--no-renames", "--ignore-submodules=none", "-r", commit)
	}
	for _, commit := range commits {
		matches := upstream[branchIDs[commit]]
		if len(matches) == 0 {
			return false
		}
		want, err := paths(commit)
		if err != nil {
			return false
		}
		matched := false
		for _, upstreamCommit := range matches {
			if got, err := paths(upstreamCommit); err == nil && got == want {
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

func (r gitRepository) patchIDs(ctx context.Context, revRange string) (map[string]string, error) {
	diff := gitCommand(ctx, r.path, "log", "--format=%H", "--no-merges", "--no-show-signature", "--no-notes",
		"--no-color", "--no-renames", "--no-ext-diff", "--no-textconv", "--no-relative", "--full-index",
		"--submodule=short", "--ignore-submodules=none", "--unified=3", revRange, "--")
	patchID := gitCommand(ctx, r.path, "patch-id", "--verbatim")
	reader, writer, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	defer reader.Close()
	defer writer.Close()
	diff.Stdout = writer
	patchID.Stdin = reader
	if err := diff.Start(); err != nil {
		return nil, err
	}
	writer.Close()
	output, patchErr := gitOutput(patchID)
	reader.Close()
	if err := errors.Join(patchErr, diff.Wait()); err != nil {
		return nil, err
	}
	ids := make(map[string]string)
	for _, line := range strings.Split(strings.TrimSuffix(output, "\n"), "\n") {
		if id, commit, ok := strings.Cut(line, " "); ok {
			ids[commit] = id
		}
	}
	return ids, nil
}

func (r gitRepository) sameTreeAfterMerge(ctx context.Context, tip string) bool {
	mainTree, err := r.read(ctx, "rev-parse", "--verify", r.mainTip+"^{tree}")
	if err != nil {
		return false
	}
	objects, err := r.read(ctx, "rev-parse", "--path-format=absolute", "--git-path", "objects")
	if err != nil {
		return false
	}
	// merge-tree may write Git objects. Use disposable storage for its
	// results so even a successful preview leaves the repository untouched.
	scratch, err := os.MkdirTemp("", "workspace-gc-git-")
	if err != nil {
		return false
	}
	defer os.RemoveAll(scratch)
	alternates := strconv.Quote(strings.TrimSuffix(objects, "\n"))
	cmd := gitCommand(ctx, r.path, "merge-tree", "--write-tree", "--no-messages", r.mainTip, tip)
	cmd.Env = append(cmd.Env, "GIT_OBJECT_DIRECTORY="+scratch, "GIT_ALTERNATE_OBJECT_DIRECTORIES="+alternates)
	out, err := gitOutput(cmd)
	return err == nil && strings.TrimSpace(out) == strings.TrimSpace(mainTree)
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
	tip, err := r.read(ctx, "rev-parse", "--verify", branch.ref)
	if err != nil || strings.TrimSpace(tip) != branch.tip {
		return gitSkip("branch tip changed since inspection")
	}
	// The expected old object ID makes a concurrent tip update fail instead
	// of deleting the new work. Git has no single operation that also locks
	// worktree checkout state, so the repo must be idle during cleanup.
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
