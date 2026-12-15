package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/unix"
)

const (
	trashRecordName = "record.json"
	trashPayload    = "payload"
)

type trashRecord struct {
	Original string
	Identity identity
}

type removalStatus string

const (
	removed removalStatus = "removed"
	skipped removalStatus = "skipped"
	pending removalStatus = "recovery pending"
	failed  removalStatus = "failed"
)

// detachError means the target was eligible but the filesystem mutation failed.
type detachError struct{ error }

type removalResult struct {
	path   string
	status removalStatus
	reason string
	trash  string
}

func statAt(dir *os.File, name string) (unix.Stat_t, error) {
	var stat unix.Stat_t
	err := unix.Fstatat(int(dir.Fd()), name, &stat, unix.AT_SYMLINK_NOFOLLOW)
	return stat, err
}

// openDirectoryForListing returns an independent file description so directory
// reads do not share an offset with the caller or with another scan.
func openDirectoryForListing(dir *os.File) (*os.File, error) {
	fd, err := unix.Openat(int(dir.Fd()), ".", unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	return os.NewFile(uintptr(fd), dir.Name()), nil
}

func inspectTrash(dir *os.File, hashed bool) (trashRecord, error) {
	var record trashRecord
	var stat unix.Stat_t
	if err := unix.Fstat(int(dir.Fd()), &stat); err != nil {
		return record, err
	}
	if stat.Mode&0o777 != 0o700 || stat.Uid != uint32(os.Getuid()) {
		return record, errors.New("quarantine is not a private owned directory")
	}
	data, err := optionalMetadata(dir, trashRecordName)
	if err != nil {
		return record, err
	}
	if err := json.Unmarshal(data, &record); err != nil {
		return record, fmt.Errorf("invalid quarantine record: %w", err)
	}
	originalName := filepath.Base(record.Original)
	validName := originalName == sessionBaseName
	if hashed {
		validName = hashedBaseName.MatchString(originalName)
	}
	if !validName || filepath.Join(filepath.Dir(dir.Name()), originalName) != record.Original || record.Identity.Inode == 0 {
		return record, errors.New("quarantine record does not identify a base in its original directory")
	}

	payload, err := statAt(dir, trashPayload)
	if err == nil {
		if payload.Mode&unix.S_IFMT != unix.S_IFDIR || payload.Uid != uint32(os.Getuid()) || fileIdentity(payload) != record.Identity {
			return record, errors.New("quarantine payload no longer matches its record")
		}
	} else if !errors.Is(err, unix.ENOENT) {
		return record, err
	}

	// Refuse directories with files we did not create. Use a separate descriptor
	// so callers can inspect the record more than once.
	listing, err := openDirectoryForListing(dir)
	if err != nil {
		return record, err
	}
	defer listing.Close()
	names, err := listing.Readdirnames(3)
	if err != nil && !errors.Is(err, io.EOF) {
		return record, err
	}
	for _, name := range names {
		if name != trashPayload && name != trashRecordName {
			return record, fmt.Errorf("unexpected quarantine entry %q", name)
		}
	}
	return record, nil
}

func lockBase(base *os.File) (*os.File, error) {
	fd, err := unix.Openat(int(base.Fd()), "lock", unix.O_RDWR|unix.O_NONBLOCK|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	lock := os.NewFile(uintptr(fd), "lock")

	var stat unix.Stat_t
	if err := unix.Fstat(fd, &stat); err != nil {
		lock.Close()
		return nil, err
	}
	if !ownedRegular(stat) || stat.Nlink != 1 {
		lock.Close()
		return nil, errors.New("Bazel lock is not a singly linked owned regular file")
	}
	// The byte range and lock family must match Bazel's lock, including
	// when a server from the Python implementation's era is still running.
	record := unix.Flock_t{Type: unix.F_WRLCK, Whence: io.SeekStart, Len: 1}
	if err := unix.FcntlFlock(lock.Fd(), unix.F_SETLK, &record); err != nil {
		lock.Close()
		return nil, fmt.Errorf("acquire Bazel lock: %w", err)
	}
	return lock, nil
}

func checkLock(base, lock *os.File) error {
	var stat unix.Stat_t
	if err := unix.Fstat(int(lock.Fd()), &stat); err != nil {
		return err
	}
	current, err := statAt(base, lock.Name())
	if err != nil {
		return err
	}
	if stat.Nlink != 1 || fileIdentity(stat) != fileIdentity(current) {
		return errors.New("Bazel lock changed after acquisition")
	}
	return nil
}

func checkPath(path string, expected identity) error {
	var stat unix.Stat_t
	if err := unix.Lstat(path, &stat); err != nil {
		return err
	}
	if fileIdentity(stat) != expected {
		return errors.New("directory changed since inspection")
	}
	return nil
}

func removeBase(ctx context.Context, finding baseFinding, readHost func(context.Context) (hostState, error), onDetach func(string)) removalResult {
	path := finding.location.path
	result := removalResult{path: path, status: skipped}
	if err := ctx.Err(); err != nil {
		result.reason = err.Error()
		return result
	}

	if strings.HasPrefix(filepath.Base(path), trashPrefix) {
		result.trash = path
		if err := reapExistingTrash(ctx, finding, readHost); err != nil {
			result.status = pending
			result.reason = err.Error()
			return result
		}
	} else {
		trash, err := detachBase(ctx, finding, readHost)
		if trash != nil {
			defer trash.Close()
			result.trash = trash.Name()
		}
		if err != nil {
			var mutation detachError
			if trash != nil {
				result.status = pending
			} else if errors.As(err, &mutation) {
				result.status = failed
			}
			result.reason = err.Error()
			return result
		}
		// The base's external links left the live namespace at detach time.
		if onDetach != nil {
			onDetach(path)
		}
		if err := reapTrash(ctx, trash, filepath.Dir(path)); err != nil {
			result.status = pending
			if !errors.Is(err, context.Canceled) {
				result.status = failed
			}
			result.reason = err.Error()
			return result
		}
	}
	result.status = removed
	return result
}

func detachBase(ctx context.Context, finding baseFinding, readHost func(context.Context) (hostState, error)) (*os.File, error) {
	path := finding.location.path
	parentPath := filepath.Dir(path)
	parent, err := openDirectory(parentPath)
	if err != nil {
		return nil, err
	}
	defer parent.Close()
	probe, err := openChildDirectory(parent, ".")
	if err != nil {
		return nil, detachError{fmt.Errorf("cannot guarantee mount-safe deletion: %w", err)}
	}
	probe.Close()
	base, err := openDirectory(path)
	if err != nil {
		return nil, err
	}
	defer base.Close()
	lock, err := lockBase(base)
	if err != nil {
		return nil, err
	}
	defer lock.Close()

	host, err := readHost(ctx)
	if err != nil {
		return nil, err
	}
	fresh := inspectBase(finding.location, host)
	if fresh.verdict != candidate {
		return nil, errors.New(fresh.reason)
	}
	if fresh.identity != finding.identity || fresh.workspace != finding.workspace {
		return nil, errors.New("output base or workspace changed since inspection")
	}
	var original unix.Stat_t
	if err := unix.Fstat(int(base.Fd()), &original); err != nil {
		return nil, err
	}
	if fileIdentity(original) != finding.identity {
		return nil, errors.New("lock belongs to a different directory")
	}

	trashPath, err := os.MkdirTemp(parentPath, trashPrefix)
	if err != nil {
		return nil, detachError{err}
	}
	trash, err := openDirectory(trashPath)
	if err != nil {
		_ = os.Remove(trashPath)
		return nil, err
	}
	detached := false
	defer func() {
		if !detached {
			_ = unix.Unlinkat(int(trash.Fd()), trashRecordName, 0)
			trash.Close()
			_ = os.Remove(trashPath)
		}
	}()
	if err := unix.Flock(int(trash.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		return nil, err
	}
	record, err := json.Marshal(trashRecord{Original: path, Identity: finding.identity})
	if err != nil {
		return nil, err
	}
	fd, err := unix.Openat(int(trash.Fd()), trashRecordName, unix.O_WRONLY|unix.O_CREAT|unix.O_EXCL|unix.O_CLOEXEC, 0o600)
	if err != nil {
		return nil, err
	}
	file := os.NewFile(uintptr(fd), trashRecordName)
	_, writeErr := file.Write(record)
	if err := errors.Join(writeErr, file.Close()); err != nil {
		return nil, err
	}
	if err := checkLock(base, lock); err != nil {
		return nil, err
	}
	current, err := statAt(parent, filepath.Base(path))
	if err != nil {
		return nil, err
	}
	if fileIdentity(current) != finding.identity {
		return nil, errors.New("output base changed before detach")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := unix.Renameat2(int(parent.Fd()), filepath.Base(path), int(trash.Fd()), trashPayload, unix.RENAME_NOREPLACE); err != nil {
		if errors.Is(err, unix.ENOENT) {
			return nil, err
		}
		return nil, detachError{err}
	}
	detached = true

	// Finish invalidating this lock before honoring cancellation. A Bazel
	// client waiting on the old inode needs to reopen the lock at the old path.
	if err := unix.Unlinkat(int(base.Fd()), "lock", 0); err != nil {
		return trash, fmt.Errorf("invalidate detached Bazel lock: %w", err)
	}
	return trash, nil
}

func reapExistingTrash(ctx context.Context, finding baseFinding, readHost func(context.Context) (hostState, error)) error {
	path := finding.location.path
	trash, err := openDirectory(path)
	if err != nil {
		return err
	}
	defer trash.Close()
	if err := unix.Flock(int(trash.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		return fmt.Errorf("acquire quarantine lock: %w", err)
	}
	if err := checkPath(path, finding.identity); err != nil {
		return err
	}
	host, err := readHost(ctx)
	if err != nil {
		return err
	}
	if mount := host.mountUnder(path); mount != "" {
		return fmt.Errorf("quarantine contains a mount at %s", mount)
	}
	record, err := inspectTrash(trash, finding.location.hashed)
	if err != nil {
		return err
	}
	payload, err := openChildDirectory(trash, trashPayload)
	if err != nil && !errors.Is(err, unix.ENOENT) {
		return err
	}
	if payload != nil {
		defer payload.Close()
		_, err := statAt(payload, "lock")
		if err == nil {
			// The original process may have died between rename and lock
			// invalidation. Complete that step only when the base is idle.
			if host.liveBases[record.Original] {
				return errors.New("a running process reports the original output base")
			}
			lock, err := lockBase(payload)
			if err != nil {
				return err
			}
			if err := checkLock(payload, lock); err != nil {
				lock.Close()
				return err
			}
			unlinkErr := unix.Unlinkat(int(payload.Fd()), "lock", 0)
			lock.Close()
			if unlinkErr != nil {
				return unlinkErr
			}
		} else if !errors.Is(err, unix.ENOENT) {
			return err
		}
	}
	return reapTrash(ctx, trash, filepath.Dir(path))
}

func openChildDirectory(parent *os.File, name string) (*os.File, error) {
	// NO_XDEV also rejects a bind mount on the same device, including
	// one added after the mount table was read.
	fd, err := unix.Openat2(int(parent.Fd()), name, &unix.OpenHow{
		Flags:   unix.O_RDONLY | unix.O_DIRECTORY | unix.O_NOFOLLOW | unix.O_CLOEXEC,
		Resolve: unix.RESOLVE_BENEATH | unix.RESOLVE_NO_SYMLINKS | unix.RESOLVE_NO_XDEV,
	})
	if err != nil {
		return nil, &os.PathError{Op: "open directory", Path: filepath.Join(parent.Name(), name), Err: err}
	}
	return os.NewFile(uintptr(fd), filepath.Join(parent.Name(), name)), nil
}

func reapTrash(ctx context.Context, trash *os.File, parentPath string) error {
	if err := eraseEntry(ctx, trash, trashPayload); err != nil {
		return err
	}
	var stat unix.Stat_t
	if err := unix.Fstat(int(trash.Fd()), &stat); err != nil {
		return err
	}
	if err := checkPath(trash.Name(), fileIdentity(stat)); err != nil {
		return err
	}
	if err := unix.Unlinkat(int(trash.Fd()), trashRecordName, 0); err != nil {
		return err
	}
	parent, err := openDirectory(parentPath)
	if err != nil {
		return err
	}
	defer parent.Close()
	return unix.Unlinkat(int(parent.Fd()), filepath.Base(trash.Name()), unix.AT_REMOVEDIR)
}

func eraseEntry(ctx context.Context, parent *os.File, name string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	dir, err := openChildDirectory(parent, name)
	switch {
	case errors.Is(err, unix.ENOENT):
		return nil
	case errors.Is(err, unix.ENOTDIR), errors.Is(err, unix.ELOOP):
		// Remove files and symlinks by name without following them.
		return unlinkEntryIfPresent(parent, name, 0)
	case err != nil:
		return err
	}
	defer dir.Close()
	if err := eraseDirectoryContents(ctx, dir); err != nil {
		return err
	}
	return unlinkEntryIfPresent(parent, name, unix.AT_REMOVEDIR)
}

func eraseDirectoryContents(ctx context.Context, dir *os.File) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	var stat unix.Stat_t
	if err := unix.Fstat(int(dir.Fd()), &stat); err != nil {
		return err
	}
	if stat.Uid != uint32(os.Getuid()) {
		return fmt.Errorf("refuse to empty directory owned by another user: %s", dir.Name())
	}
	if stat.Mode&0o300 != 0o300 {
		if err := unix.Fchmod(int(dir.Fd()), stat.Mode&0o777|0o700); err != nil {
			return err
		}
	}
	for {
		names, err := dir.Readdirnames(128)
		for _, child := range names {
			if err := eraseEntry(ctx, dir, child); err != nil {
				return err
			}
		}
		if errors.Is(err, io.EOF) || errors.Is(err, unix.ENOENT) {
			// Another garbage collector may remove this directory while its
			// descriptor is open. The caller still checks the parent name.
			break
		}
		if err != nil {
			return err
		}
	}
	return nil
}

func unlinkEntryIfPresent(parent *os.File, name string, flags int) error {
	err := unix.Unlinkat(int(parent.Fd()), name, flags)
	if errors.Is(err, unix.ENOENT) {
		return nil
	}
	return err
}
