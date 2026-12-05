package main

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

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

type repoCacheOutcome struct{ removalResult }

func (p repoCachePlan) pruneEntries(ctx context.Context, contents *os.File, items []repoCacheFinding, events chan<- any) {
	if len(items) == 0 || ctx.Err() != nil {
		return
	}
	trash, results, err := p.detachCacheEntries(ctx, contents, items)
	if err != nil {
		status := failed
		if errors.Is(err, errRepoCacheBusy) || errors.Is(err, context.Canceled) {
			status = skipped
		}
		for _, item := range items {
			events <- repoCacheOutcome{removalResult{path: item.path, status: status, reason: err.Error()}}
		}
		return
	}
	if trash != nil {
		defer trash.Close()
	}
	for _, result := range results {
		if result.trash != "" {
			if err := eraseEntry(ctx, trash, filepath.Base(result.trash)); err != nil {
				result.status, result.reason = failed, err.Error()
				if errors.Is(err, context.Canceled) {
					result.status = pending
				}
			} else {
				result.status, result.trash = removed, ""
			}
		}
		events <- repoCacheOutcome{result}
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
	trash, err := openChildDirectory(contents, repoCacheTrash)
	if err != nil {
		return nil, nil, err
	}
	if err := unix.Fstat(int(trash.Fd()), &stat); err != nil || stat.Uid != uint32(os.Getuid()) {
		trash.Close()
		return nil, nil, errors.Join(errors.New("cannot verify ownership of repo cache trash"), err)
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
	destination := rand.Text()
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
