package main

import (
	"bytes"
	"context"
	"crypto/md5"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func canonicalTemp(t *testing.T) string {
	t.Helper()
	path, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return path
}

func writeFixture(t *testing.T, path string, contents []byte) {
	t.Helper()
	if err := os.WriteFile(path, contents, 0o600); err != nil {
		t.Fatal(err)
	}
}

func installGitWrapper(t *testing.T, dir, script string) {
	t.Helper()
	git, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	wrapper := filepath.Join(dir, "git")
	if err := os.WriteFile(wrapper, []byte("#!/bin/sh\n"+script+"\nexec \"$GC_REAL_GIT\" \"$@\"\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GC_REAL_GIT", git)
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
}

func runWorkspaceGC(t *testing.T, ctx context.Context, root string, args ...string) string {
	t.Helper()
	t.Setenv("HOME", root)
	t.Setenv("XDG_STATE_HOME", filepath.Join(root, "state"))
	var output bytes.Buffer
	command := newCommand()
	command.SetOut(&output)
	command.SetErr(&output)
	command.SetArgs(args)
	if err := command.ExecuteContext(ctx); err != nil {
		t.Fatalf("workspace-gc %v: %v\n%s", args, err, &output)
	}
	return output.String()
}

func createBase(t *testing.T, root, workspace string) baseLocation {
	t.Helper()
	path := filepath.Join(root, fmt.Sprintf("%x", md5.Sum([]byte(workspace))))
	if err := os.MkdirAll(path, 0o700); err != nil {
		t.Fatal(err)
	}
	writeFixture(t, filepath.Join(path, "README"), []byte("WORKSPACE: "+workspace+"\n"))
	writeFixture(t, filepath.Join(path, "lock"), nil)
	return baseLocation{path: path, hashed: true}
}

func absentHost(context.Context) (hostState, error) { return hostState{}, nil }

func fixtureGit(t *testing.T, path string, args ...string) string {
	t.Helper()
	out, err := gitOutput(gitCommand(t.Context(), path, args...))
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSuffix(out, "\n")
}

func createGitRepository(t *testing.T) string {
	t.Helper()
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_COUNT", "0")
	root := canonicalTemp(t)
	fixtureGit(t, root, "init", "-b", "devel")
	fixtureGit(t, root, "config", "user.email", "workspace-gc-test@example.invalid")
	fixtureGit(t, root, "config", "user.name", "workspace-gc Test")
	fixtureGit(t, root, "commit", "--allow-empty", "-m", "initial")
	setFixtureDefault(t, root)
	return root
}

func openFixtureRepository(t *testing.T, path string) gitRepository {
	t.Helper()
	repo, err := openGitRepository(t.Context(), path)
	if err != nil {
		t.Fatalf("open repository %q: %v", path, err)
	}
	return repo
}

func fixtureWorktrees(t *testing.T, repo gitRepository) []gitWorktree {
	t.Helper()
	trees, err := repo.worktrees(t.Context())
	if err != nil {
		t.Fatalf("list worktrees in %q: %v", repo.path, err)
	}
	return trees
}

func setFixtureDefault(t *testing.T, path string) {
	t.Helper()
	fixtureGit(t, path, "update-ref", "refs/remotes/origin/devel", "HEAD")
	fixtureGit(t, path, "symbolic-ref", "refs/remotes/origin/HEAD", "refs/remotes/origin/devel")
}

func fixtureWorktree(t *testing.T, repository, branch string) string {
	t.Helper()
	path := filepath.Join(canonicalTemp(t), "worktree")
	fixtureGit(t, repository, "worktree", "add", "-b", branch, "--", path)
	return path
}

func pauseBeforeFirstRebaseReplay(t *testing.T, path, onto string) string {
	t.Helper()
	editor := filepath.Join(canonicalTemp(t), "invalid-sequence-editor")
	writeFixture(t, editor, []byte("#!/bin/sh\nprintf 'invalid\\n' > \"$1\"\n"))
	if err := os.Chmod(editor, 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := gitOutput(gitCommand(t.Context(), path, "-c", "sequence.editor="+editor, "rebase", "--interactive", "--onto", onto, onto)); err == nil {
		t.Fatal("invalid rebase todo unexpectedly succeeded")
	}
	status := fixtureGit(t, path, "status", "--porcelain=v1")
	if status != "" {
		t.Fatalf("paused rebase fixture is not porcelain-clean: %q", status)
	}
	if head := fixtureGit(t, path, "rev-parse", "HEAD"); head != onto {
		t.Fatalf("paused rebase HEAD is %s, want landed base %s", head, onto)
	}
	state := fixtureGit(t, path, "rev-parse", "--path-format=absolute", "--git-path", "rebase-merge")
	if _, err := os.Stat(state); err != nil {
		t.Fatalf("paused rebase state is absent at %q: %v", state, err)
	}
	t.Cleanup(func() {
		if _, err := gitOutput(gitCommand(context.Background(), path, "rebase", "--abort")); err != nil {
			t.Errorf("abort disposable paused rebase: %v", err)
		}
	})
	return state
}

func fixtureClone(t *testing.T, source, remote string) string {
	t.Helper()
	clone := filepath.Join(canonicalTemp(t), "clone")
	fixtureCloneAt(t, source, remote, clone)
	return clone
}

func fixtureCloneAt(t *testing.T, source, remote, clone string) {
	t.Helper()
	fixtureGit(t, source, "clone", "--no-local", "--", source, clone)
	fixtureGit(t, clone, "remote", "set-url", "origin", remote)
	fixtureGit(t, clone, "config", "user.name", "workspace-gc Test")
	fixtureGit(t, clone, "config", "user.email", "workspace-gc-test@example.invalid")
}

func newCacheFixture(t *testing.T) repoCachePlan {
	t.Helper()
	root := canonicalTemp(t)
	plan := repoCachePlan{outputRoot: root, sessionRoot: filepath.Join(root, ".claude", "session-env")}
	if err := os.MkdirAll(plan.contents(), 0o700); err != nil {
		t.Fatal(err)
	}
	return plan
}

func createCacheEntry(t *testing.T, plan repoCachePlan, id int) string {
	t.Helper()
	path := filepath.Join(plan.contents(), strings.Repeat("a", 64), fmt.Sprintf("00000000-0000-0000-0000-%012x", id))
	if err := os.MkdirAll(path, 0o700); err != nil {
		t.Fatal(err)
	}
	writeFixture(t, path+recordedInputsSuffix, []byte("inputs"))
	writeFixture(t, filepath.Join(path, "payload"), []byte("cache contents"))
	return path
}

func linkCacheEntry(t *testing.T, base, name, path string) {
	t.Helper()
	external := filepath.Join(base, "external")
	if err := os.MkdirAll(external, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(path, filepath.Join(external, name)); err != nil {
		t.Fatal(err)
	}
}

func executeRepoCache(t *testing.T, ctx context.Context, plan repoCachePlan, args ...string) string {
	t.Helper()
	return runWorkspaceGC(t, ctx, plan.outputRoot, append([]string{"repo-cache", "--bazel-output-user-root", plan.outputRoot, "--repo", "/missing-repo"}, args...)...)
}

func assertCacheEntry(t *testing.T, path string, present bool) {
	t.Helper()
	for _, path := range []string{path, path + recordedInputsSuffix} {
		_, err := os.Lstat(path)
		if (present && err != nil) || (!present && !errors.Is(err, os.ErrNotExist)) {
			t.Errorf("%q: expected present=%t, stat returned %v", path, present, err)
		}
	}
}
