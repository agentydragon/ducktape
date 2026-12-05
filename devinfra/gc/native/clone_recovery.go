package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/unix"
)

const cloneTrashPrefix = ".workspace-gc-clone-"

type cloneErasePending struct{ error }

// The receipt lives outside Bazel output bases, which may disappear before
// the clone's recursive erase finishes. Its inode checks limit recovery to the
// directory moved by the original cleanup.
type cloneReceipt struct {
	Source, Original, Quarantine string
	Directory, Payload           identity
}

type detachedClone struct {
	cloneReceipt
	receiptPath string
}

func loadDetachedClones(dir, source string) ([]detachedClone, error) {
	if dir == "" {
		return nil, nil
	}
	state, err := openDirectory(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer state.Close()
	names, err := state.Readdirnames(-1)
	if err != nil {
		return nil, err
	}
	var clones []detachedClone
	var errs error
	for _, name := range names {
		if !strings.HasPrefix(name, "clone-") {
			continue
		}
		receiptPath := filepath.Join(dir, name)
		data, err := optionalMetadata(state, name)
		if err == nil && len(data) != 0 {
			var record cloneReceipt
			err = json.Unmarshal(data, &record)
			if err == nil && record.Source == source {
				clones = append(clones, detachedClone{record, receiptPath})
			}
		}
		if err != nil {
			errs = errors.Join(errs, fmt.Errorf("read clone recovery receipt %q: %w", receiptPath, err))
		}
	}
	return clones, errs
}

func saveCloneReceipt(dir string, record cloneReceipt) (string, error) {
	if dir == "" {
		return "", errors.New("clone recovery directory is unavailable")
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	file, err := os.CreateTemp(dir, ".clone-")
	if err != nil {
		return "", err
	}
	writeErr := json.NewEncoder(file).Encode(record)
	if err := errors.Join(writeErr, file.Close()); err != nil {
		_ = os.Remove(file.Name())
		return "", err
	}
	path := filepath.Join(dir, strings.TrimPrefix(filepath.Base(file.Name()), "."))
	if err := os.Rename(file.Name(), path); err != nil {
		_ = os.Remove(file.Name())
		return "", err
	}
	return path, nil
}

// lock opens the recorded quarantine without following symlinks or mounts.
func (c detachedClone) lock() (*os.File, error) {
	if !filepath.IsAbs(c.Original) || c.Original != filepath.Clean(c.Original) ||
		filepath.Dir(c.Original) != filepath.Dir(c.Quarantine) ||
		!strings.HasPrefix(filepath.Base(c.Quarantine), cloneTrashPrefix) ||
		c.Directory.Inode == 0 || c.Payload.Inode == 0 {
		return nil, errors.New("invalid clone recovery receipt")
	}
	parent, err := openDirectory(filepath.Dir(c.Quarantine))
	if err != nil {
		return nil, err
	}
	defer parent.Close()
	trash, err := openChildDirectory(parent, filepath.Base(c.Quarantine))
	if err != nil {
		return nil, err
	}
	var stat unix.Stat_t
	if err = unix.Fstat(int(trash.Fd()), &stat); err == nil {
		if stat.Uid != uint32(os.Getuid()) || stat.Mode&0o777 != 0o700 || fileIdentity(stat) != c.Directory {
			err = errors.New("clone quarantine no longer matches its receipt")
		}
	}
	if err == nil {
		err = unix.Flock(int(trash.Fd()), unix.LOCK_EX|unix.LOCK_NB)
	}
	if err != nil {
		trash.Close()
		return nil, err
	}
	return trash, nil
}

func (c detachedClone) erase(ctx context.Context, trash *os.File) error {
	stat, err := statAt(trash, trashPayload)
	if err == nil {
		if stat.Mode&unix.S_IFMT != unix.S_IFDIR || stat.Uid != uint32(os.Getuid()) || fileIdentity(stat) != c.Payload {
			return errors.New("clone quarantine payload no longer matches its receipt")
		}
		if err := eraseEntry(ctx, trash, trashPayload); err != nil {
			return err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err := checkPath(trash.Name(), c.Directory); err != nil {
		return err
	}
	if err := os.Remove(trash.Name()); err != nil {
		return err
	}
	return removeCloneReceipt(c.receiptPath)
}

func removeCloneReceipt(path string) error {
	err := os.Remove(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

func (c detachedClone) recover(ctx context.Context) error {
	trash, err := c.lock()
	if errors.Is(err, os.ErrNotExist) {
		// The initial removal may have finished before removing its receipt.
		return removeCloneReceipt(c.receiptPath)
	}
	if err == nil {
		defer trash.Close()
		err = c.erase(ctx, trash)
	}
	if err != nil {
		return cloneErasePending{fmt.Errorf("recover clone quarantine %q: %w", c.Quarantine, err)}
	}
	return nil
}
