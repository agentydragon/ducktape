package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"github.com/prometheus/procfs"
	"golang.org/x/sync/errgroup"
	"golang.org/x/sys/unix"
)

type cloneWorkspace struct {
	gitWorktree
	id identity
}

type cloneSnapshot struct {
	repo    gitRepository
	gitDir  identity
	members []cloneWorkspace
	refs    []gitBranch
}

type foreignClone struct {
	root, upstream, remoteURL string
	githubRepo                string
	bases                     []baseFinding
	discoveredRoots           []string
}

func remoteURLs(ctx context.Context, path string) (map[string][]string, error) {
	output, err := gitOutput(gitCommand(ctx, path, "config", "--null", "--get-regexp", "^remote[.].*[.]url$"))
	var exit *exec.ExitError
	if err != nil && (!errors.As(err, &exit) || exit.ExitCode() != 1) {
		return nil, err
	}
	urlCounts := map[string]int{}
	for entry := range strings.SplitSeq(output, "\x00") {
		if entry == "" {
			continue
		}
		key, value, _ := strings.Cut(entry, "\n")
		if !strings.HasPrefix(key, "remote.") || !strings.HasSuffix(key, ".url") || strings.ContainsAny(value, "\r\n") {
			return nil, fmt.Errorf("malformed remote URL configuration in %q", path)
		}
		name := strings.TrimSuffix(strings.TrimPrefix(key, "remote."), ".url")
		if name == "" || strings.ContainsAny(name, "\r\n") || value == "" {
			return nil, fmt.Errorf("malformed remote URL configuration in %q", path)
		}
		urlCounts[name]++
	}

	names := make([]string, 0, len(urlCounts))
	for name := range urlCounts {
		names = append(names, name)
	}
	slices.Sort(names)
	remotes := make(map[string][]string, len(urlCounts))
	for _, name := range names {
		effective, err := gitOutput(gitCommand(ctx, path, "remote", "get-url", "--all", name))
		if err != nil {
			return nil, fmt.Errorf("resolve effective fetch URLs for remote %q in %q: %w", name, path, err)
		}
		if !strings.HasSuffix(effective, "\n") {
			return nil, fmt.Errorf("malformed effective fetch URLs for remote %q in %q", name, path)
		}
		urls := strings.Split(strings.TrimSuffix(effective, "\n"), "\n")
		if len(urls) != urlCounts[name] {
			return nil, fmt.Errorf("remote %q in %q has %d configured URLs but Git resolved %d fetch URLs", name, path, urlCounts[name], len(urls))
		}
		for _, value := range urls {
			if value == "" || strings.ContainsRune(value, '\r') {
				return nil, fmt.Errorf("malformed effective fetch URL for remote %q in %q", name, path)
			}
			normalized := normalizeRemote(path, value)
			if normalized == "" {
				return nil, fmt.Errorf("cannot safely interpret effective fetch URL for remote %q in %q", name, path)
			}
			remotes[name] = append(remotes[name], normalized)
		}
	}
	return remotes, nil
}

func normalizeRemote(path, remote string) string {
	if remote == "" {
		return ""
	}
	if strings.Contains(remote, "://") {
		address, err := url.Parse(remote)
		if err != nil || (address.Hostname() == "" && address.Scheme != "file") || address.RawQuery != "" || address.Fragment != "" {
			return ""
		}
		switch address.Scheme {
		case "http", "https", "ssh", "git":
			return "remote:" + strings.ToLower(address.Host) + "/" + strings.TrimSuffix(strings.Trim(address.Path, "/"), ".git")
		case "file":
			if address.Host == "" || address.Host == "localhost" {
				remote = address.Path
				if remote == "" {
					return ""
				}
			} else {
				return ""
			}
		default:
			return ""
		}
	} else if host, project, ok := strings.Cut(remote, ":"); ok && host != "" && !strings.ContainsRune(host, '/') {
		if _, hostname, ok := strings.Cut(host, "@"); ok {
			host = hostname
		}
		return "remote:" + strings.ToLower(host) + "/" + strings.TrimSuffix(strings.Trim(project, "/"), ".git")
	}
	if !filepath.IsAbs(remote) {
		remote = filepath.Join(path, remote)
	}
	if resolved, err := filepath.EvalSymlinks(remote); err == nil {
		remote = resolved
	}
	return "local:" + filepath.Clean(remote)
}

func overlapCheckout(path string, trees []gitWorktree) bool {
	for _, tree := range trees {
		if within(path, tree.path) || within(tree.path, path) {
			return true
		}
	}
	return false
}

func cloneRoot(ctx context.Context, workspace string, trees []gitWorktree) string {
	if overlapCheckout(workspace, trees) {
		return ""
	}
	common, err := gitOutput(gitCommand(ctx, workspace, "rev-parse", "--path-format=absolute", "--git-common-dir"))
	gitDir := strings.TrimSuffix(common, "\n")
	if err != nil || !filepath.IsAbs(gitDir) || filepath.Base(gitDir) != ".git" {
		return ""
	}
	root := filepath.Dir(gitDir)
	if overlapCheckout(root, trees) {
		return ""
	}
	return root
}

func discoverForeignClones(ctx context.Context, repo gitRepository, trees []gitWorktree, bases <-chan baseFinding) ([]foreignClone, error) {
	remotes, err := remoteURLs(ctx, trees[0].path)
	if err != nil {
		return nil, err
	}
	shared := map[string]bool{}
	for _, urls := range remotes {
		for _, value := range urls {
			shared[value] = true
		}
	}
	if len(shared) == 0 {
		return nil, nil
	}

	roots := map[string][]baseFinding{}
	byWorkspace := map[string]string{}
	for bases != nil {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case base, ok := <-bases:
			if !ok {
				bases = nil
				continue
			}
			root, known := byWorkspace[base.workspace]
			if !known {
				root = cloneRoot(ctx, base.workspace, trees)
				byWorkspace[base.workspace] = root
			}
			if root != "" {
				roots[root] = append(roots[root], base)
			}
		}
	}

	paths := make([]string, 0, len(roots))
	for root := range roots {
		paths = append(paths, root)
	}
	slices.Sort(paths)
	var result []foreignClone
	var errs error
	for _, root := range paths {
		matching, err := remoteURLs(ctx, root)
		if err != nil {
			errs = errors.Join(errs, fmt.Errorf("inspect remotes for %q: %w", root, err))
			continue
		}
		var names []string
		for name, urls := range matching {
			// Git fetches from the first URL in a remote with multiple URLs.
			if shared[urls[0]] {
				names = append(names, name)
			}
		}
		if len(names) == 0 {
			continue
		}
		slices.Sort(names)
		name := names[0]
		if slices.Contains(names, "origin") {
			name = "origin"
		}
		upstream := matching[name][0]
		githubRepo, _ := githubRepositoryIdentity(upstream)
		result = append(result, foreignClone{
			root: root, upstream: name, remoteURL: upstream, githubRepo: githubRepo,
			bases: roots[root], discoveredRoots: paths,
		})
	}
	return result, errs
}

func ownedCloneDirectory(path string) (identity, error) {
	exists, err := checkWorktreePath(path)
	if err != nil || !exists {
		return identity{}, err
	}
	var stat unix.Stat_t
	if err := unix.Lstat(path, &stat); err != nil {
		return identity{}, err
	}
	if stat.Mode&unix.S_IFMT != unix.S_IFDIR || stat.Uid != uint32(os.Getuid()) {
		return identity{}, fmt.Errorf("%q is not an owned directory", path)
	}
	return fileIdentity(stat), nil
}

func (c foreignClone) snapshot(ctx context.Context, known []gitWorktree) (cloneSnapshot, error) {
	var snapshot cloneSnapshot
	archive, err := ownedCloneDirectory(filepath.Join(c.root, ".git"))
	if err != nil || archive == (identity{}) {
		return snapshot, errors.New("clone does not have an owned, independent .git directory")
	}
	snapshot.gitDir = archive
	// Recheck the remote pairing too, since it is used for landed-work proof.
	current, err := remoteURLs(ctx, c.root)
	if err != nil {
		return snapshot, err
	}
	urls := current[c.upstream]
	if len(urls) == 0 || urls[0] != c.remoteURL {
		return snapshot, errors.New("shared remote changed since discovery")
	}

	snapshot.repo, err = openGitRepositoryWithRemote(ctx, c.root, c.upstream)
	if err != nil {
		return snapshot, err
	}
	snapshot.repo.githubRepository = c.githubRepo
	members, err := snapshot.repo.worktrees(ctx)
	if err != nil {
		return snapshot, err
	}
	if members[0].path != c.root || members[0].bare {
		return snapshot, errors.New("Git could not confirm this clone's primary checkout")
	}
	for _, member := range members {
		if overlapCheckout(member.path, known) {
			return snapshot, fmt.Errorf("clone member overlaps a protected checkout at %q", member.path)
		}
		if member.path != c.root && within(c.root, member.path) {
			return snapshot, fmt.Errorf("clone is nested inside its linked checkout at %q", member.path)
		}
		for _, other := range c.discoveredRoots {
			if other == c.root || !within(other, member.path) {
				continue
			}
			if _, err := os.Lstat(other); !errors.Is(err, os.ErrNotExist) {
				return snapshot, fmt.Errorf("checkout contains another independent repository at %q", other)
			}
		}
		id, err := ownedCloneDirectory(member.path)
		if err != nil {
			return snapshot, err
		}
		snapshot.members = append(snapshot.members, cloneWorkspace{member, id})
	}
	if snapshot.members[0].id == (identity{}) {
		return snapshot, errors.New("primary checkout is absent")
	}
	snapshot.refs, err = snapshot.repo.refs(ctx)
	return snapshot, err
}

func inspectForeignClone(ctx context.Context, source gitRepository, clone cloneSnapshot, prs map[string]pullRequestStatus, bases []baseFinding) (verdict, string) {
	clone.repo.mergeBatch = new(mergeProofBatch)
	defer clone.repo.mergeBatch.close()
	source.mergeBatch = new(mergeProofBatch)
	defer source.mergeBatch.close()
	for _, base := range bases {
		if base.verdict != candidate && !base.waitsForWorkspace {
			return keep, fmt.Sprintf("associated output base %q is in use or needs review", base.location.path)
		}
	}
	trees := make([]gitWorktree, 0, len(clone.members))
	for _, member := range clone.members {
		trees = append(trees, member.gitWorktree)
	}
	use, err := worktreeUsage(ctx, trees)
	if err != nil {
		return review, err.Error()
	}
	// Submodules can have independent local refs even when git status is clean.
	if _, err := os.Lstat(filepath.Join(clone.repo.path, ".git", "modules")); !errors.Is(err, os.ErrNotExist) {
		return keep, "clone contains submodule Git data"
	}
	proven := map[gitBranch]bool{}
	for _, member := range trees {
		finding := inspectWorktree(ctx, member, false, use)
		if member.bare {
			return review, "clone has a bare worktree registration"
		}
		if finding.verdict == "" {
			finding = classifyGitItem(ctx, clone.repo, gitTarget{worktree: &member}, prs[member.ref], nil)
		} else if finding.verdict == candidate {
			// A missing checkout still has a registered tip. It can hold
			// detached work found nowhere else in the clone.
			finding = classifyGitItem(ctx, clone.repo, gitTarget{branch: gitBranch{member.ref, member.tip}}, prs[member.ref], nil)
		}
		if finding.verdict != candidate {
			return finding.verdict, fmt.Sprintf("%q: %s", member.path, finding.reason)
		}
		proven[gitBranch{ref: member.ref, tip: member.tip}] = true
	}

	// Unlike worktree removal, removing the clone also destroys its local refs.
	sourcePRDefault := sync.OnceValues(func() (string, error) {
		return source.githubDefault(ctx, clone.repo.githubRepository)
	})
	for _, ref := range clone.refs {
		switch {
		case strings.HasPrefix(ref.ref, "refs/heads/"):
			if proven[ref] {
				continue
			}
			status := prs[ref.ref]
			if blocked, reason := status.block(); blocked != "" {
				return blocked, fmt.Sprintf("%s: %s", ref.ref, reason)
			}
			// The clone can prove containment in the PR head even after a squash
			// when the source checkout has never had the original commits.
			if clone.repo.githubRepository != "" && slices.ContainsFunc(status.prs, func(pr pullRequest) bool { return pr.State == "MERGED" }) {
				base, err := sourcePRDefault()
				if err != nil {
					return review, fmt.Sprintf("%s: %v", ref.ref, err)
				}
				if base != "" && clone.repo.mergedPRLanding(ctx, ref.tip, base, status.prs) != "" {
					continue
				}
			}
			preserved, err := source.provesCloneBranch(ctx, ref)
			if err != nil {
				return review, fmt.Sprintf("%s: %v", ref.ref, err)
			}
			if !preserved {
				return review, fmt.Sprintf("%s: branch tip is unshared and not proven landed in the source checkout", ref.ref)
			}
		case strings.HasPrefix(ref.ref, "refs/remotes/"):
			continue
		case ref.ref == "refs/stash":
			return keep, "clone contains stashed work"
		default:
			value, err := source.read(ctx, "rev-parse", "--verify", ref.ref)
			if err != nil || strings.TrimSpace(value) != ref.tip {
				return review, fmt.Sprintf("clone contains an unshared ref at %q", ref.ref)
			}
		}
	}
	return candidate, "clean, idle checkouts and local work proven safe"
}

func (r gitRepository) githubDefault(ctx context.Context, repository string) (string, error) {
	remotes, err := remoteURLs(ctx, r.path)
	if err != nil {
		return "", err
	}
	matches := func(urls []string) bool {
		if len(urls) == 0 {
			return false
		}
		slug, ok := githubRepositoryIdentity(urls[0])
		return ok && slug == repository
	}
	if matches(remotes[r.remote]) {
		return r.name(), nil
	}
	var defaultName string
	for remote, urls := range remotes {
		if !matches(urls) {
			continue
		}
		upstream, err := openGitRepositoryWithRemote(ctx, r.path, remote)
		if err != nil {
			continue
		}
		if defaultName != "" && defaultName != upstream.name() {
			return "", nil
		}
		defaultName = upstream.name()
	}
	return defaultName, nil
}

func (r gitRepository) provesCloneBranch(ctx context.Context, branch gitBranch) (bool, error) {
	// Cached refs in the clone can outlive the upstream history they point to.
	// Require the source to have the object before considering retention or landing.
	if _, err := r.read(ctx, "cat-file", "-e", branch.tip+"^{commit}"); err != nil {
		return false, fmt.Errorf("cannot verify the tip in the source checkout: %w", err)
	}
	cmd := gitCommand(ctx, r.path, "for-each-ref", "--format=%(refname)%00%(objectname)", branch.ref)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	output, err := cmd.Output()
	if err != nil {
		return false, fmt.Errorf("cannot inspect source ref: %w: %s", err, strings.TrimSpace(stderr.String()))
	}
	// Git can warn and omit a broken ref while still exiting successfully.
	if stderr.Len() != 0 {
		return false, fmt.Errorf("cannot inspect source ref: %s", strings.TrimSpace(stderr.String()))
	}
	for line := range strings.SplitSeq(string(output), "\n") {
		if line == branch.ref+"\x00"+branch.tip {
			return true, nil
		}
	}
	return r.landed(ctx, branch.tip, nil) != "", nil
}

type clonePRResult struct {
	ready  chan struct{}
	status pullRequestStatus
}

type clonePRCache struct {
	mu   sync.Mutex
	refs map[clonePRKey]*clonePRResult
}

type clonePRKey struct {
	repository, ref string
}

// Each worker claims only the names it introduces. A different clone can use
// a shared name as soon as its batch arrives, even if other batches are slow.
func (cache *clonePRCache) check(ctx context.Context, repo gitRepository, repository string, refs []gitBranch, lookup pullRequests, events chan<- gitEvent) map[string]pullRequestStatus {
	if lookup == nil {
		return nil
	}
	results := map[string]*clonePRResult{}
	var claimed []string
	cache.mu.Lock()
	for _, ref := range refs {
		if !strings.HasPrefix(ref.ref, "refs/heads/") {
			continue
		}
		key := clonePRKey{repository: repository, ref: ref.ref}
		result := cache.refs[key]
		if result == nil {
			result = &clonePRResult{ready: make(chan struct{})}
			cache.refs[key] = result
			claimed = append(claimed, ref.ref)
		}
		results[ref.ref] = result
	}
	cache.mu.Unlock()
	if len(claimed) != 0 {
		fetchClonePRs(ctx, repo, claimed, results, lookup, events)
	}

	prs := make(map[string]pullRequestStatus, len(results))
	for ref, result := range results {
		select {
		case <-ctx.Done():
			return nil
		case <-result.ready:
			prs[ref] = result.status
		}
	}
	return prs
}

func fetchClonePRs(ctx context.Context, repo gitRepository, claimed []string, results map[string]*clonePRResult,
	lookup pullRequests, events chan<- gitEvent,
) {
	batches := make(chan pullRequestBatch)
	go func() {
		defer close(batches)
		lookup(ctx, repo, claimed, batches)
	}()
	events <- gitCheckingPRs{true}
	defer func() { events <- gitCheckingPRs{false} }()
	pending := make(map[string]*clonePRResult, len(claimed))
	for _, ref := range claimed {
		pending[ref] = results[ref]
	}
	var lookupErr error
	for batch := range batches {
		lookupErr = errors.Join(lookupErr, batch.err)
		for _, ref := range batch.refs {
			if result := pending[ref]; result != nil {
				status, ok := batch.results[ref]
				if !ok {
					status.unknown = true
				}
				result.status = status
				close(result.ready)
				delete(pending, ref)
			}
		}
	}
	// A GitHub lookup that omitted a ref cannot prove that it has no open PR.
	for _, result := range pending {
		result.status.unknown = true
		close(result.ready)
	}
	if lookupErr != nil && ctx.Err() == nil {
		events <- gitProblem{lookupErr, false}
	}
}

type cloneRemovalJob struct {
	clone    foreignClone
	snapshot cloneSnapshot
	finding  gitFinding
	prs      map[string]pullRequestStatus
}

func runForeignClones(ctx context.Context, repo gitRepository, trees []gitWorktree, plan gitPlan, events chan<- gitEvent) {
	source := trees[0].path
	detached, receiptErr := loadDetachedClones(plan.cloneRecoveryDir, source)
	if receiptErr != nil {
		events <- gitProblem{receiptErr, false}
	}
	clones, err := discoverForeignClones(ctx, repo, trees, plan.cloneBases)
	if err != nil && ctx.Err() == nil {
		events <- gitProblem{err, false}
	}
	if ctx.Err() != nil {
		return
	}
	inventory := gitInventory{kind: gitForeignClones, total: len(clones) + len(detached)}
	if plan.deleteForeignClones {
		paths := make([]string, 0, inventory.total)
		for _, clone := range clones {
			paths = append(paths, clone.root)
		}
		for _, clone := range detached {
			paths = append(paths, clone.Quarantine)
		}
		inventory.filesystems = measureFilesystems(paths)
	}
	events <- inventory
	var recovery sync.WaitGroup
	defer recovery.Wait()
	recovery.Go(func() {
		for _, clone := range detached {
			if ctx.Err() != nil {
				return
			}
			finding := gitFinding{gitForeignClones, clone.Quarantine, candidate, "detached by a previous workspace-gc run"}
			events <- finding
			if plan.deleteForeignClones {
				finished := repo.startRemoval()
				err := clone.recover(ctx)
				finished()
				events <- gitRemoval(finding, err)
			}
		}
	})
	var deletes chan cloneRemovalJob
	if plan.deleteForeignClones {
		deletes = make(chan cloneRemovalJob, len(clones))
		done := make(chan struct{})
		go func() {
			defer close(done)
			for job := range deletes {
				if ctx.Err() == nil {
					removeForeignClone(ctx, repo, job, plan.cloneRecoveryDir, source, events)
				}
			}
		}()
		defer func() {
			close(deletes)
			<-done
		}()
	}

	prsCache := clonePRCache{refs: map[clonePRKey]*clonePRResult{}}
	var scans errgroup.Group
	scans.SetLimit(2)
	for _, clone := range clones {
		if ctx.Err() != nil {
			break
		}
		scans.Go(func() error {
			if ctx.Err() != nil {
				return nil
			}
			snapshot, err := clone.snapshot(ctx, trees)
			if err != nil {
				if ctx.Err() == nil {
					events <- gitFinding{gitForeignClones, clone.root, review, err.Error()}
				}
				return nil
			}
			var prs map[string]pullRequestStatus
			if clone.githubRepo != "" {
				prs = prsCache.check(ctx, snapshot.repo, clone.githubRepo, snapshot.refs, plan.lookup, events)
			}
			if ctx.Err() != nil {
				return nil
			}
			finding := gitFinding{kind: gitForeignClones, item: clone.root}
			finding.verdict, finding.reason = inspectForeignClone(ctx, repo, snapshot, prs, clone.bases)
			if ctx.Err() == nil {
				events <- finding
				if finding.verdict == candidate && deletes != nil {
					deletes <- cloneRemovalJob{clone, snapshot, finding, prs}
				}
			}
			return nil
		})
	}
	_ = scans.Wait()
}

func removeForeignClone(ctx context.Context, repo gitRepository, job cloneRemovalJob, recoveryDir, source string, events chan<- gitEvent) {
	outcome := gitRemoval(job.finding, job.clone.remove(ctx, repo, job.snapshot, job.prs, recoveryDir, source))
	events <- outcome
	if outcome.status == removed {
		for _, base := range job.clone.bases {
			if _, err := os.Lstat(base.workspace); errors.Is(err, os.ErrNotExist) {
				events <- gitRemovedCloneWorkspace(base.workspace)
			}
		}
	}
}

func (c foreignClone) revalidate(ctx context.Context, source gitRepository, original cloneSnapshot, prs map[string]pullRequestStatus) error {
	known, err := source.worktrees(ctx)
	if err != nil {
		return err
	}
	fresh, err := c.snapshot(ctx, known)
	if err != nil {
		return gitSkip(err.Error())
	}
	if fresh.repo.gitSnapshot != original.repo.gitSnapshot || fresh.gitDir != original.gitDir ||
		!slices.Equal(fresh.members, original.members) || !slices.Equal(fresh.refs, original.refs) {
		return gitSkip("clone registration, directory, or refs changed since inspection")
	}

	proc, err := procfs.NewDefaultFS()
	if err != nil {
		return err
	}
	host, err := readHost(ctx, proc)
	if err != nil {
		return err
	}
	var associated []baseFinding
	for _, base := range c.bases {
		if _, err := os.Lstat(base.location.path); errors.Is(err, os.ErrNotExist) {
			continue
		}
		current := inspectBase(base.location, host)
		if current.workspace == "" {
			// A concurrent authorized base deletion can finish while we read it.
			if _, err := os.Lstat(base.location.path); errors.Is(err, os.ErrNotExist) {
				continue
			}
		}
		if current.workspace != base.workspace {
			return gitSkip("cannot confirm the associated output base's workspace")
		}
		associated = append(associated, current)
	}
	if !source.defaultUnchanged(ctx) {
		return gitSkip("source default branch changed since inspection")
	}
	if verdict, reason := inspectForeignClone(ctx, source, fresh, prs, associated); verdict != candidate {
		return gitSkip(reason)
	}
	return nil
}

func (c foreignClone) remove(ctx context.Context, source gitRepository, original cloneSnapshot, prs map[string]pullRequestStatus, recoveryDir, sourceRoot string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	finished := source.startRemoval()
	defer finished()
	parent, err := openDirectory(filepath.Dir(c.root))
	if err != nil {
		return err
	}
	defer parent.Close()
	dir, err := openChildDirectory(parent, filepath.Base(c.root))
	if err != nil {
		return gitSkip(err.Error())
	}
	defer dir.Close()
	if err := unix.Flock(int(dir.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		return gitSkip("cannot lock independent clone: " + err.Error())
	}
	if err := c.revalidate(ctx, source, original, prs); err != nil {
		return err
	}
	repo := original.repo
	for _, member := range original.members[1:] {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if id, err := ownedCloneDirectory(member.path); err != nil || id != member.id {
			return gitSkip("clone worktree changed before removal")
		}
		if err := repo.removeWorktree(ctx, member.gitWorktree); err != nil {
			return err
		}
	}
	if len(original.members) > 1 {
		original.members = original.members[:1]
		if err := c.revalidate(ctx, source, original, prs); err != nil {
			return err
		}
	}

	// Keep the recovery lock across the rename and erase. A second invocation
	// can see the receipt as soon as it is published.
	quarantine, err := os.MkdirTemp(parent.Name(), cloneTrashPrefix)
	if err != nil {
		return err
	}
	trash, err := openDirectory(quarantine)
	if err != nil {
		_ = os.Remove(quarantine)
		return err
	}
	defer trash.Close()
	retain := false
	defer func() {
		if !retain {
			_ = os.Remove(quarantine)
		}
	}()
	if err := unix.Flock(int(trash.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		return err
	}
	var trashStat unix.Stat_t
	if err := unix.Fstat(int(trash.Fd()), &trashStat); err != nil {
		return err
	}
	name := filepath.Base(c.root)
	current, err := statAt(parent, name)
	if err != nil || fileIdentity(current) != original.members[0].id {
		return gitSkip("clone directory changed before removal")
	}
	record := cloneReceipt{
		Source: sourceRoot, Original: c.root, Quarantine: quarantine,
		Directory: fileIdentity(trashStat), Payload: original.members[0].id,
	}
	receiptPath, err := saveCloneReceipt(recoveryDir, record)
	if err != nil {
		return fmt.Errorf("record clone quarantine: %w", err)
	}
	defer func() {
		if !retain {
			_ = removeCloneReceipt(receiptPath)
		}
	}()
	if err := ctx.Err(); err != nil {
		return err
	}
	operation, err := gitOperationInProgress(ctx, c.root)
	if err != nil {
		_ = os.Remove(quarantine)
		return gitSkip(err.Error())
	}
	if operation != "" {
		_ = os.Remove(quarantine)
		return gitSkip(operation)
	}
	if err := unix.Renameat2(int(parent.Fd()), name, int(trash.Fd()), trashPayload, unix.RENAME_NOREPLACE); err != nil {
		return err
	}
	retain = true
	payload, err := statAt(trash, trashPayload)
	if err != nil || fileIdentity(payload) != original.members[0].id {
		if err := unix.Renameat2(int(trash.Fd()), trashPayload, int(parent.Fd()), name, unix.RENAME_NOREPLACE); err != nil {
			return fmt.Errorf("clone changed during detach and could not be restored from %q: %w", quarantine, err)
		}
		retain = false
		return gitSkip("clone changed during detach")
	}
	detached := detachedClone{record, receiptPath}
	if err := detached.erase(ctx, trash); err != nil {
		return cloneErasePending{fmt.Errorf("detached clone at %q: %w", quarantine, err)}
	}
	return nil
}
