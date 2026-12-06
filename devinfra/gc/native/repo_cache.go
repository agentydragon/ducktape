package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"golang.org/x/sys/unix"
)

const (
	repoCacheEntries     itemKind = "Repo cache"
	recordedInputsSuffix          = ".recorded_inputs"
	repoCacheLock                 = "gc_lock"
	repoCacheTrash                = "_trash"
)

var (
	repoHashName  = regexp.MustCompile("^[0-9a-f]{64}$")
	repoEntryName = regexp.MustCompile("^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$")
)

// cacheEvent is emitted by the repo-cache lane and consumed by the coordinator.
// Only the lane owns closing the event stream.
type cacheEvent interface{ cacheEvent() }

type repoCachePlan struct {
	outputRoot, sessionRoot string
	eraseCacheEntry         func(context.Context, *os.File, removalResult) removalResult
	scanEntries             func(context.Context, *os.File, hostState) ([]repoCacheFinding, error)
	scanReferences          func(context.Context, string) (map[string][]string, error)
}

func (p repoCachePlan) contents() string {
	return filepath.Join(p.outputRoot, "cache", "repos", "v1", "contents")
}

type repoCacheFinding struct {
	path     string
	identity identity
	lastUsed time.Time
	verdict  verdict
	reason   string
	promoted bool
	recovery bool
}

type repoCacheActivity string

type repoCacheInventory struct {
	total       int
	filesystems []filesystemUsage
}

type repoCacheProblem struct{ err error }

func (repoCacheActivity) cacheEvent()  {}
func (repoCacheInventory) cacheEvent() {}
func (repoCacheFinding) cacheEvent()   {}
func (repoCacheOutcome) cacheEvent()   {}
func (repoCacheProblem) cacheEvent()   {}

type repoCacheScanResult struct {
	items []repoCacheFinding
	err   error
}

type repoCacheReferencesResult struct {
	refs map[string][]string
	err  error
}

// openRepoCache resolves configuration symlinks once. Mutation uses directory
// descriptors rooted at the resulting cache and rechecks its identity.
func openRepoCache(path string) (*os.File, error) {
	path, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	path, err = filepath.EvalSymlinks(path)
	if err != nil {
		return nil, err
	}
	return openDirectory(path)
}

func openRepoCacheScanDirectory(contents *os.File) (*os.File, error) {
	fd, err := unix.Openat(int(contents.Fd()), ".", unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	return os.NewFile(uintptr(fd), contents.Name()), nil
}

func inspectRepoCacheEntry(hash *os.File, name string, host hostState) repoCacheFinding {
	item := repoCacheFinding{path: filepath.Join(hash.Name(), name), verdict: review}
	stat, err := statAt(hash, name)
	switch {
	case err != nil:
		item.reason = err.Error()
	case stat.Mode&unix.S_IFMT != unix.S_IFDIR || stat.Uid != uint32(os.Getuid()):
		item.reason = "entry is not an owned directory"
	case host.mountUnder(item.path) != "":
		item.reason = "entry contains a mount"
	default:
		inputs, err := statAt(hash, name+recordedInputsSuffix)
		switch {
		case errors.Is(err, os.ErrNotExist):
			item.reason = "no .recorded_inputs file beside the entry"
		case err != nil:
			item.reason = err.Error()
		case !ownedRegular(inputs):
			item.reason = ".recorded_inputs is not an owned regular file"
		default:
			item.identity = fileIdentity(stat)
			item.lastUsed = time.Unix(inputs.Mtim.Sec, inputs.Mtim.Nsec)
			item.verdict = candidate
		}
	}
	return item
}

func scanRepoCache(ctx context.Context, contents *os.File, host hostState) ([]repoCacheFinding, error) {
	hashes, err := contents.ReadDir(-1)
	if err != nil {
		return nil, err
	}
	var findings []repoCacheFinding
	for _, entry := range hashes {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		name := entry.Name()
		if name == repoCacheTrash {
			findings = append(findings, scanPendingCacheEntries(ctx, contents, host)...)
			continue
		}
		if name == repoCacheLock {
			continue
		}
		if !repoHashName.MatchString(name) {
			findings = append(findings, repoCacheFinding{path: filepath.Join(contents.Name(), name), verdict: review, reason: "not a cache hash directory"})
			continue
		}
		findings = append(findings, scanRepoCacheHash(ctx, contents, name, host)...)
	}
	return findings, ctx.Err()
}

func scanRepoCacheHash(ctx context.Context, contents *os.File, name string, host hostState) []repoCacheFinding {
	bad := func(name, reason string) repoCacheFinding {
		return repoCacheFinding{path: filepath.Join(contents.Name(), name), verdict: review, reason: reason}
	}
	hash, err := openChildDirectory(contents, name)
	if err != nil {
		return []repoCacheFinding{bad(name, err.Error())}
	}
	defer hash.Close()
	entries, err := hash.ReadDir(-1)
	if err != nil {
		return []repoCacheFinding{bad(name, err.Error())}
	}
	names := make(map[string]bool, len(entries))
	for _, entry := range entries {
		names[entry.Name()] = true
	}
	var findings []repoCacheFinding
	for _, entry := range entries {
		if ctx.Err() != nil {
			break
		}
		child := entry.Name()
		if uuid, ok := strings.CutSuffix(child, recordedInputsSuffix); ok && repoEntryName.MatchString(uuid) {
			if !names[uuid] {
				findings = append(findings, bad(filepath.Join(name, child), ".recorded_inputs file without its contents directory"))
			}
		} else if repoEntryName.MatchString(child) {
			findings = append(findings, inspectRepoCacheEntry(hash, child, host))
		} else {
			findings = append(findings, bad(filepath.Join(name, child), "not a cache entry"))
		}
	}
	return findings
}

// references takes a fresh inventory for every detach batch. An unreadable
// base or link makes the result unsafe for deletion. Absent external trees
// and dangling targets carry no live references.
func (p repoCachePlan) references(ctx context.Context, contents string) (map[string][]string, error) {
	bases, err := discoverBases(p.outputRoot, p.sessionRoot)
	if err != nil {
		return nil, err
	}
	refs := map[string][]string{}
	dirs := map[string]string{}
	for _, base := range bases {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		name := filepath.Base(base.path)
		if strings.HasPrefix(name, trashPrefix) || strings.HasPrefix(name, oldTrashPrefix) {
			continue
		}
		external := filepath.Join(base.path, "external")
		paths, err := externalCacheRefs(ctx, external, contents, dirs)
		if err != nil {
			return nil, fmt.Errorf("incomplete reference scan at %q: %w", external, err)
		}
		for path := range paths {
			refs[path] = append(refs[path], base.path)
		}
	}
	return refs, nil
}

func externalCacheRefs(ctx context.Context, external, contents string, dirs map[string]string) (map[string]bool, error) {
	path, err := filepath.EvalSymlinks(external)
	if errors.Is(err, os.ErrNotExist) {
		if _, statErr := os.Lstat(external); errors.Is(statErr, os.ErrNotExist) {
			// A broken symlink to an output base, as opposed to an absent
			// external directory, leaves the inventory incomplete.
			base, baseErr := os.Lstat(filepath.Dir(external))
			if baseErr != nil && !errors.Is(baseErr, os.ErrNotExist) {
				return nil, baseErr
			}
			if baseErr == nil && base.Mode()&os.ModeSymlink != 0 {
				if _, targetErr := filepath.EvalSymlinks(filepath.Dir(external)); targetErr != nil {
					return nil, targetErr
				}
			}
			return nil, nil
		}
	}
	if err != nil {
		return nil, err
	}
	dir, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer dir.Close()
	return scanExternalCacheLinks(ctx, dir, filepath.Dir(external), contents, dirs)
}

func scanExternalCacheLinks(ctx context.Context, dir *os.File, base, contents string, dirs map[string]string) (map[string]bool, error) {
	path := dir.Name()
	paths := map[string]bool{}
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		children, readErr := dir.ReadDir(256)
		for _, child := range children {
			if child.Type()&os.ModeSymlink == 0 {
				continue
			}
			target, err := os.Readlink(filepath.Join(path, child.Name()))
			if errors.Is(err, os.ErrNotExist) || errors.Is(err, unix.EINVAL) {
				continue
			}
			if err != nil {
				return nil, err
			}
			if !filepath.IsAbs(target) {
				target = path + "/" + target
			}
			resolved, err := resolveCacheTarget(target, dirs)
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			if err != nil {
				return nil, err
			}
			if relative, err := filepath.Rel(contents, resolved); err == nil {
				parts := strings.SplitN(relative, "/", 3)
				if len(parts) >= 2 && repoHashName.MatchString(parts[0]) && repoEntryName.MatchString(parts[1]) {
					paths[filepath.Join(contents, parts[0], parts[1])] = true
				}
			}
		}
		if errors.Is(readErr, io.EOF) {
			return paths, nil
		}
		if errors.Is(readErr, os.ErrNotExist) {
			if _, err := os.Lstat(base); errors.Is(err, os.ErrNotExist) {
				// An output-base removal can erase the external directory
				// while this read descriptor is still open.
				return nil, nil
			}
		}
		if readErr != nil {
			return nil, readErr
		}
	}
}

// Bazel normally links straight to a UUID directory. Resolve the parent once
// per hash, including configured cache aliases. Resolve indirect leaf links
// as well so an alias through a different directory still protects the entry.
func resolveCacheTarget(target string, dirs map[string]string) (string, error) {
	i := strings.LastIndexByte(target, '/')
	parent, name := target[:i+1], target[i+1:]
	resolved, ok := dirs[parent]
	if !ok {
		var err error
		resolved, err = filepath.EvalSymlinks(parent)
		if err != nil {
			return "", err
		}
		dirs[parent] = resolved
	}
	path := filepath.Join(resolved, name)
	stat, err := os.Lstat(path)
	if err != nil {
		return "", err
	}
	if stat.Mode()&os.ModeSymlink != 0 || name == ".." {
		return filepath.EvalSymlinks(target)
	}
	return path, nil
}

type deferredRepoCacheEntry struct {
	finding   repoCacheFinding
	remaining int
}

func runRepoCache(ctx context.Context, plan repoCachePlan, prune bool, removedBases <-chan string, events chan<- cacheEvent) {
	contents, err := openRepoCache(plan.contents())
	if errors.Is(err, os.ErrNotExist) {
		events <- repoCacheInventory{}
		return
	}
	if err != nil {
		events <- repoCacheProblem{err}
		return
	}
	defer contents.Close()
	host, err := cacheMounts()
	if err != nil {
		events <- repoCacheProblem{err}
		return
	}
	scanEntries := plan.scanEntries
	if scanEntries == nil {
		scanEntries = scanRepoCache
	}
	scanCtx, cancelScans := context.WithCancel(ctx)
	defer cancelScans()
	scanContents, err := openRepoCacheScanDirectory(contents)
	if err != nil {
		events <- repoCacheProblem{err}
		return
	}
	contentsPath := contents.Name()
	inventoryResults := make(chan repoCacheScanResult, 1)
	referencesResults := make(chan repoCacheReferencesResult, 1)
	var recovery sync.WaitGroup
	defer recovery.Wait()
	events <- repoCacheActivity("Scanning cache entries and checking Bazel references")
	go func() {
		defer scanContents.Close()
		items, err := scanEntries(scanCtx, scanContents, host)
		inventoryResults <- repoCacheScanResult{items: items, err: err}
	}()
	scanReferences := plan.scanReferences
	if scanReferences == nil {
		scanReferences = plan.references
	}
	go func() {
		refs, err := scanReferences(scanCtx, contentsPath)
		// A reference scan failure leaves cache entries for review.
		referencesResults <- repoCacheReferencesResult{refs: refs, err: err}
	}()
	var items []repoCacheFinding
	var refs map[string][]string
	var refsErr error
	inventoryReady, referencesReady := false, false
	for !inventoryReady || !referencesReady {
		select {
		case result := <-inventoryResults:
			inventoryReady = true
			if result.err != nil {
				cancelScans()
				events <- repoCacheActivity("")
				events <- repoCacheProblem{result.err}
				return
			}
			items = result.items
			inventory := repoCacheInventory{total: len(items)}
			if prune {
				inventory.filesystems = measureFilesystems([]string{filepath.Join(contentsPath, repoCacheLock)})
			}
			events <- inventory
			// Already-detached entries have left Bazel's lookup namespace.
			// Their erasure can proceed while references to live entries are scanned.
			var recoveryItems []repoCacheFinding
			active := items[:0]
			for _, item := range items {
				if !item.recovery {
					active = append(active, item)
					continue
				}
				events <- item
				if prune && item.verdict == candidate {
					recoveryItems = append(recoveryItems, item)
				}
			}
			items = active
			if prune && len(recoveryItems) != 0 {
				recovery.Add(1)
				go func() {
					defer recovery.Done()
					plan.resumeCacheEntries(ctx, contents, recoveryItems, events)
				}()
			}
			if !referencesReady {
				events <- repoCacheActivity("Checking Bazel references")
			}
		case result := <-referencesResults:
			referencesReady = true
			refs, refsErr = result.refs, result.err
			if !inventoryReady {
				events <- repoCacheActivity("Scanning cache entries")
			}
		case <-ctx.Done():
			cancelScans()
			events <- repoCacheActivity("")
			return
		}
	}
	events <- repoCacheActivity("")
	var ready []repoCacheFinding
	waiting := map[string][]*deferredRepoCacheEntry{}
	for _, item := range items {
		if ctx.Err() != nil {
			return
		}
		if item.verdict == candidate {
			parents := refs[item.path]
			switch {
			case refsErr != nil:
				item.verdict, item.reason = review, refsErr.Error()
			case len(parents) != 0:
				item.verdict, item.reason = keep, fmt.Sprintf("referenced by %d output base(s)", len(parents))
				if prune && removedBases != nil {
					deferred := &deferredRepoCacheEntry{item, len(parents)}
					for _, base := range parents {
						waiting[base] = append(waiting[base], deferred)
					}
				}
			default:
				item.reason = "no output base references it"
				if prune {
					ready = append(ready, item)
				}
			}
		}
		events <- item
	}
	if !prune {
		return
	}
	// Each live entry can be queued once. The coordinator can detach new
	// batches without waiting for earlier recursive erasures to finish.
	jobs := make(chan repoCacheEraseJob, len(items))
	var erasers sync.WaitGroup
	// Two workers let small entries complete beside a large erasure while
	// keeping concurrent disk IO bounded.
	for range min(2, len(items)) {
		erasers.Go(func() {
			for job := range jobs {
				result := plan.eraseDetachedCacheEntry(ctx, contents, job, events)
				events <- repoCacheOutcome{removalResult: result}
			}
		})
	}
	defer func() {
		close(jobs)
		erasers.Wait()
	}()

	promote := func(base string) {
		for _, item := range waiting[base] {
			item.remaining--
			if item.remaining == 0 {
				finding := item.finding
				finding.verdict, finding.reason, finding.promoted = candidate, "eligible after output base cleanup", true
				events <- finding
				ready = append(ready, finding)
			}
		}
		delete(waiting, base)
	}
	for {
		plan.pruneEntries(ctx, contents, ready, jobs, events)
		ready = nil
		if len(waiting) == 0 || removedBases == nil {
			return
		}
		select {
		case <-ctx.Done():
			return
		case base, ok := <-removedBases:
			if !ok {
				return
			}
			promote(base)
		}
		if len(ready) == 0 || len(waiting) == 0 {
			continue
		}
		// A fresh reference inventory is required for each batch under
		// Bazel's exclusive lock. Joins need not be buffered to share one
		// check. Bound the wait from the first promotion so a slow base
		// does not hold up cache erasure, and skip it for the initial batch.
		deadline := time.After(50 * time.Millisecond)
	collect:
		for len(waiting) > 0 {
			select {
			case <-ctx.Done():
				return
			case <-deadline:
				break collect
			case base, ok := <-removedBases:
				if !ok {
					removedBases = nil
					break collect
				}
				promote(base)
			}
		}
	}
}
