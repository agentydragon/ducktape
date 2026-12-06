package main

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strconv"

	"github.com/prometheus/procfs"
	"golang.org/x/sys/unix"
)

func cacheMounts() (hostState, error) {
	proc, err := procfs.NewDefaultFS()
	if err != nil {
		return hostState{}, err
	}
	return readMounts(proc)
}

var errRepoCacheBusy = errors.New("repo contents cache is busy")

func lockRepoCache(contents *os.File) (*os.File, error) {
	fd, err := unix.Openat(int(contents.Fd()), repoCacheLock, unix.O_RDWR|unix.O_CREAT|unix.O_NONBLOCK|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0o644)
	if err != nil {
		return nil, err
	}
	lock := os.NewFile(uintptr(fd), repoCacheLock)
	var stat unix.Stat_t
	if err := unix.Fstat(fd, &stat); err != nil {
		lock.Close()
		return nil, err
	}
	if !ownedRegular(stat) || stat.Nlink != 1 {
		lock.Close()
		return nil, errors.New("repo cache lock is not a singly linked owned regular file")
	}
	// Bazel commands hold a shared POSIX record lock on this file for
	// their entire lifetime. Take its exclusive lock without waiting.
	record := unix.Flock_t{Type: unix.F_WRLCK, Whence: io.SeekStart}
	if err := unix.FcntlFlock(lock.Fd(), unix.F_SETLK, &record); err != nil {
		lock.Close()
		if errors.Is(err, unix.EAGAIN) || errors.Is(err, unix.EACCES) {
			return nil, errRepoCacheBusy
		}
		return nil, err
	}
	return lock, nil
}

type repoCacheOutcome struct {
	removalResult
	busy bool
}

type repoCacheEraseJob struct {
	trashIdentity identity
	result        removalResult
}

func (p repoCachePlan) eraseDetachedCacheEntry(ctx context.Context, contents *os.File, job repoCacheEraseJob, events chan<- cacheEvent) removalResult {
	result := job.result
	if err := ctx.Err(); err != nil {
		result.reason = err.Error()
		return result
	}
	trash, err := openCacheTrash(contents)
	if err != nil {
		result.status, result.reason = failed, err.Error()
		return result
	}
	defer trash.Close()
	var stat unix.Stat_t
	if err := unix.Fstat(int(trash.Fd()), &stat); err != nil {
		result.status, result.reason = failed, err.Error()
		return result
	}
	if fileIdentity(stat) != job.trashIdentity {
		result.status, result.reason = failed, "repo cache trash directory changed since detach"
		return result
	}
	return p.eraseCacheEntryWithProgress(ctx, trash, result, events)
}

func (p repoCachePlan) eraseCacheEntryWithProgress(ctx context.Context, trash *os.File, result removalResult, events chan<- cacheEvent) removalResult {
	erase := p.eraseCacheEntry
	if erase == nil {
		erase = finishCacheEntry
	}
	events <- cleanupRemoval{started: true}
	defer func() { events <- cleanupRemoval{} }()
	return erase(ctx, trash, result)
}

// Include the detached directory identity in its name so a subsequent run
// can resume our erasure without touching Bazel's own trash.
var pendingCacheName = regexp.MustCompile(`^workspace-gc-([0-9a-f]+)-([0-9a-f]+)-[A-Z2-7]{26,}$`)

func pendingCacheIdentity(name string) (identity, bool) {
	parts := pendingCacheName.FindStringSubmatch(name)
	if parts == nil {
		return identity{}, false
	}
	device, devErr := strconv.ParseUint(parts[1], 16, 64)
	inode, inoErr := strconv.ParseUint(parts[2], 16, 64)
	return identity{Device: device, Inode: inode}, devErr == nil && inoErr == nil && inode != 0
}

func openCacheTrash(contents *os.File) (*os.File, error) {
	trash, err := openChildDirectory(contents, repoCacheTrash)
	if err != nil {
		return nil, err
	}
	var stat unix.Stat_t
	if err := unix.Fstat(int(trash.Fd()), &stat); err != nil || stat.Uid != uint32(os.Getuid()) {
		trash.Close()
		return nil, errors.Join(errors.New("cannot verify ownership of repo cache trash"), err)
	}
	return trash, nil
}

func scanPendingCacheEntries(ctx context.Context, contents *os.File, host hostState) []repoCacheFinding {
	trash, err := openCacheTrash(contents)
	if errors.Is(err, unix.ENOENT) {
		return nil
	}
	if err != nil {
		return []repoCacheFinding{{path: filepath.Join(contents.Name(), repoCacheTrash), verdict: review, reason: err.Error()}}
	}
	defer trash.Close()
	names, err := trash.Readdirnames(-1)
	if err != nil {
		return []repoCacheFinding{{path: trash.Name(), verdict: review, reason: err.Error()}}
	}
	var findings []repoCacheFinding
	for _, name := range names {
		if ctx.Err() != nil {
			break
		}
		expected, ok := pendingCacheIdentity(name)
		if !ok {
			continue
		}
		stat, err := statAt(trash, name)
		if errors.Is(err, unix.ENOENT) {
			continue
		}
		item := repoCacheFinding{path: filepath.Join(trash.Name(), name), verdict: review, recovery: true}
		switch {
		case err != nil:
			item.reason = err.Error()
		case !matchesPendingCacheEntry(stat, expected):
			item.reason = "detached repo cache entry no longer matches its name"
		case host.mountUnder(item.path) != "":
			item.reason = "detached repo cache entry contains a mount"
		default:
			item.verdict, item.reason = candidate, "detached by a previous workspace-gc run"
		}
		findings = append(findings, item)
	}
	return findings
}

func matchesPendingCacheEntry(stat unix.Stat_t, expected identity) bool {
	return stat.Mode&unix.S_IFMT == unix.S_IFDIR && stat.Uid == uint32(os.Getuid()) && fileIdentity(stat) == expected
}

func (p repoCachePlan) resumeCacheEntries(ctx context.Context, contents *os.File, items []repoCacheFinding, events chan<- cacheEvent) {
	if len(items) == 0 || ctx.Err() != nil {
		return
	}
	var stat unix.Stat_t
	err := unix.Fstat(int(contents.Fd()), &stat)
	if err == nil && stat.Uid != uint32(os.Getuid()) {
		err = errors.New("repo contents cache is owned by a different user")
	}
	if err == nil {
		err = checkPath(contents.Name(), fileIdentity(stat))
	}
	var trash *os.File
	if err == nil {
		trash, err = openCacheTrash(contents)
	}
	if trash != nil {
		defer trash.Close()
	}
	for _, item := range items {
		result := removalResult{path: item.path, trash: item.path, status: pending}
		switch {
		case errors.Is(err, unix.ENOENT):
			result.status, result.trash = removed, ""
		case err != nil:
			result.reason = err.Error()
		default:
			// Check mounts again before each recursive erase. openat2 checks
			// for mount crossings if the topology changes during erasure.
			host, err := cacheMounts()
			switch {
			case err != nil:
				result.reason = err.Error()
			case host.mountUnder(item.path) != "":
				result.reason = "detached repo cache entry contains a mount"
			default:
				result = p.eraseCacheEntryWithProgress(ctx, trash, result, events)
			}
		}
		events <- repoCacheOutcome{removalResult: result}
	}
}

func finishCacheEntry(ctx context.Context, trash *os.File, result removalResult) removalResult {
	err := reapCacheEntry(ctx, trash, filepath.Base(result.trash))
	switch {
	case err == nil:
		result.status, result.trash = removed, ""
	case errors.Is(err, context.Canceled), errors.Is(err, unix.EWOULDBLOCK):
		result.status, result.reason = pending, err.Error()
	default:
		result.status, result.reason = failed, err.Error()
	}
	return result
}

func reapCacheEntry(ctx context.Context, trash *os.File, name string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	expected, ok := pendingCacheIdentity(name)
	if !ok {
		return errors.New("unexpected repo cache trash name")
	}
	entry, err := openChildDirectory(trash, name)
	if errors.Is(err, unix.ENOENT) {
		return nil
	}
	if err != nil {
		return err
	}
	defer entry.Close()
	if err := unix.Flock(int(entry.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		return fmt.Errorf("acquire repo cache trash entry lock: %w", err)
	}
	var stat unix.Stat_t
	if err := unix.Fstat(int(entry.Fd()), &stat); err != nil {
		return err
	}
	if !matchesPendingCacheEntry(stat, expected) {
		return errors.New("detached repo cache entry no longer matches its name")
	}
	if err := eraseDirectoryContents(ctx, entry); err != nil {
		return err
	}
	stat, err = statAt(trash, name)
	if errors.Is(err, unix.ENOENT) {
		return nil
	}
	if err != nil {
		return err
	}
	if !matchesPendingCacheEntry(stat, expected) {
		return errors.New("detached repo cache entry changed during erasure")
	}
	return unlinkEntryIfPresent(trash, name, unix.AT_REMOVEDIR)
}

func (p repoCachePlan) pruneEntries(ctx context.Context, contents *os.File, items []repoCacheFinding, jobs chan<- repoCacheEraseJob, events chan<- cacheEvent) {
	if len(items) == 0 || ctx.Err() != nil {
		return
	}
	trash, results, err := p.detachCacheEntries(ctx, contents, items)
	if err != nil {
		status := failed
		busy := errors.Is(err, errRepoCacheBusy)
		if busy || errors.Is(err, context.Canceled) {
			status = skipped
		}
		for _, item := range items {
			events <- repoCacheOutcome{removalResult: removalResult{path: item.path, status: status, reason: err.Error()}, busy: busy}
		}
		return
	}
	var trashStat unix.Stat_t
	if trash != nil {
		defer trash.Close()
		err = unix.Fstat(int(trash.Fd()), &trashStat)
	}
	for _, result := range results {
		if result.trash != "" {
			if err == nil {
				// Workers reopen this directory and verify its identity. A
				// backlog of detached batches cannot hold open descriptors.
				jobs <- repoCacheEraseJob{trashIdentity: fileIdentity(trashStat), result: result}
				continue
			}
			result.status, result.reason = failed, fmt.Sprintf("inspect repo cache trash: %v", err)
		}
		events <- repoCacheOutcome{removalResult: result}
	}
}

// Only metadata changes happen under gc_lock. Recursive deletion takes place
// after it is released, so an independent Bazel build can proceed.
func (p repoCachePlan) detachCacheEntries(ctx context.Context, contents *os.File, items []repoCacheFinding) (*os.File, []removalResult, error) {
	var stat unix.Stat_t
	if err := unix.Fstat(int(contents.Fd()), &stat); err != nil {
		return nil, nil, err
	}
	if stat.Uid != uint32(os.Getuid()) {
		return nil, nil, errors.New("repo contents cache is owned by a different user")
	}
	lock, err := lockRepoCache(contents)
	if err != nil {
		return nil, nil, fmt.Errorf("acquire repo contents cache lock: %w", err)
	}
	defer lock.Close()
	if err := checkPath(contents.Name(), fileIdentity(stat)); err != nil {
		return nil, nil, err
	}
	refs, refsErr := p.references(ctx, contents.Name())
	if ctx.Err() != nil {
		return nil, nil, ctx.Err()
	}
	var results []removalResult
	if refsErr != nil {
		for _, item := range items {
			results = append(results, removalResult{path: item.path, status: skipped, reason: refsErr.Error()})
		}
		return nil, results, nil
	}
	host, err := cacheMounts()
	if err != nil {
		return nil, nil, err
	}
	if err := unix.Mkdirat(int(contents.Fd()), repoCacheTrash, 0o700); err != nil && !errors.Is(err, os.ErrExist) {
		return nil, nil, err
	}
	trash, err := openCacheTrash(contents)
	if err != nil {
		return nil, nil, err
	}
	for _, item := range items {
		result := removalResult{path: item.path, status: skipped}
		switch {
		case ctx.Err() != nil:
			result.reason = ctx.Err().Error()
		case len(refs[item.path]) != 0:
			result.reason = fmt.Sprintf("now referenced by %d output base(s)", len(refs[item.path]))
		default:
			result = detachCacheEntry(ctx, contents, lock, trash, item, host)
		}
		results = append(results, result)
	}
	return trash, results, nil
}

func detachCacheEntry(ctx context.Context, contents, lock, trash *os.File, item repoCacheFinding, host hostState) removalResult {
	result := removalResult{path: item.path, status: skipped}
	hash, err := openChildDirectory(contents, filepath.Base(filepath.Dir(item.path)))
	if err != nil {
		result.reason = err.Error()
		return result
	}
	defer hash.Close()
	name := filepath.Base(item.path)
	fresh := inspectRepoCacheEntry(hash, name, host)
	if fresh.verdict != candidate {
		result.reason = fresh.reason
		return result
	}
	if fresh.identity != item.identity {
		result.reason = "entry was replaced since inspection"
		return result
	}
	// Ensure the entry did not become a mount after the mount table was read.
	entry, err := openChildDirectory(hash, name)
	if err != nil {
		result.reason = err.Error()
		return result
	}
	var stat unix.Stat_t
	err = unix.Fstat(int(entry.Fd()), &stat)
	entry.Close()
	if err != nil || fileIdentity(stat) != item.identity {
		result.reason = "entry changed before detach"
		return result
	}
	if err := checkLock(contents, lock); err != nil {
		result.reason = err.Error()
		return result
	}
	if err := ctx.Err(); err != nil {
		result.reason = err.Error()
		return result
	}

	// Match Bazel's ordering: remove the recorded inputs, then detach the
	// now unreachable directory. Finish both steps before observing Ctrl-C.
	destination := fmt.Sprintf("workspace-gc-%x-%x-%s", item.identity.Device, item.identity.Inode, rand.Text())
	if err := unix.Unlinkat(int(hash.Fd()), name+recordedInputsSuffix, 0); err != nil {
		result.status, result.reason = failed, err.Error()
		return result
	}
	if err := unix.Renameat2(int(hash.Fd()), name, int(trash.Fd()), destination, unix.RENAME_NOREPLACE); err != nil {
		result.status, result.reason = failed, fmt.Sprintf("detach entry after removing recorded inputs: %v", err)
		return result
	}
	result.status, result.trash = pending, filepath.Join(trash.Name(), destination)
	return result
}
