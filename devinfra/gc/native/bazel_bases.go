package main

import (
	"bytes"
	"context"
	"crypto/md5"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/prometheus/procfs"
	"golang.org/x/sys/unix"
)

const (
	sessionBaseName = "bazel-output-base"
	trashPrefix     = ".workspace-gc-base-"
	oldTrashPrefix  = ".bazel-output-base-gc-"
	metadataLimit   = 4 << 20
)

var hashedBaseName = regexp.MustCompile(`^[0-9a-f]{32}$`)

type baseLocation struct {
	path   string
	hashed bool
}

type verdict string

const (
	candidate verdict = "candidate"
	keep      verdict = "keep"
	review    verdict = "review"
)

type identity struct {
	Device uint64
	Inode  uint64
}

func fileIdentity(stat unix.Stat_t) identity {
	return identity{Device: stat.Dev, Inode: stat.Ino}
}

type baseFinding struct {
	location          baseLocation
	verdict           verdict
	reason            string
	workspace         string
	identity          identity
	waitsForWorkspace bool
}

type hostState struct {
	mounts        []string
	liveBases     map[string]bool
	unreadablePID map[int]error
}

var mountEscapes = strings.NewReplacer(`\040`, " ", `\011`, "\t", `\012`, "\n", `\134`, `\`)

func readMounts(proc procfs.FS) (hostState, error) {
	var state hostState
	mounts, err := proc.GetMounts()
	if err != nil {
		return state, fmt.Errorf("read mounts: %w", err)
	}
	for _, mount := range mounts {
		state.mounts = append(state.mounts, mountEscapes.Replace(mount.MountPoint))
	}
	return state, nil
}

func readHost(ctx context.Context, proc procfs.FS) (hostState, error) {
	state, err := readMounts(proc)
	if err != nil {
		return state, err
	}
	state.liveBases, state.unreadablePID = map[string]bool{}, map[int]error{}
	processes, err := proc.AllProcs()
	if err != nil {
		return state, fmt.Errorf("list processes: %w", err)
	}
	for _, process := range processes {
		if err := ctx.Err(); err != nil {
			return state, err
		}
		args, err := process.CmdLine()
		if err != nil {
			if !errors.Is(err, os.ErrNotExist) {
				state.unreadablePID[process.PID] = err
			}
			continue
		}
		for _, arg := range args {
			if base, ok := strings.CutPrefix(arg, "--output_base="); ok && filepath.IsAbs(base) {
				state.liveBases[filepath.Clean(base)] = true
				if resolved, err := filepath.EvalSymlinks(base); err == nil {
					state.liveBases[resolved] = true
				}
			}
		}
	}
	return state, nil
}

func within(path, directory string) bool {
	relative, err := filepath.Rel(directory, path)
	return err == nil && relative != ".." && !strings.HasPrefix(relative, ".."+string(filepath.Separator))
}

func (h hostState) mountUnder(path string) string {
	for _, mount := range h.mounts {
		if within(mount, path) {
			return mount
		}
	}
	return ""
}

func discoverBases(root, sessionRoot string) ([]baseLocation, error) {
	var locations []baseLocation
	seen := map[string]bool{}
	add := func(parent, name string, hashed bool) {
		path := filepath.Join(parent, name)
		if !seen[path] {
			locations = append(locations, baseLocation{path: path, hashed: hashed})
			seen[path] = true
		}
	}

	readRoot := func(path string) (string, []os.DirEntry, error) {
		resolved, err := filepath.EvalSymlinks(path)
		if errors.Is(err, os.ErrNotExist) {
			return "", nil, nil
		}
		if err != nil {
			return "", nil, err
		}
		resolved, err = filepath.Abs(resolved)
		if err != nil {
			return "", nil, err
		}
		entries, err := os.ReadDir(resolved)
		return resolved, entries, err
	}

	outputRoot, entries, outputErr := readRoot(root)
	for _, entry := range entries {
		name := entry.Name()
		if hashedBaseName.MatchString(name) || strings.HasPrefix(name, trashPrefix) || strings.HasPrefix(name, oldTrashPrefix) {
			add(outputRoot, name, true)
		}
	}

	sessionRoot, sessions, sessionErr := readRoot(sessionRoot)
	for _, session := range sessions {
		if !session.IsDir() && session.Type()&os.ModeSymlink == 0 {
			continue
		}
		sessionPath := filepath.Join(sessionRoot, session.Name())
		entries, err := os.ReadDir(sessionPath)
		if !errors.Is(err, os.ErrNotExist) {
			sessionErr = errors.Join(sessionErr, err)
		}
		for _, entry := range entries {
			name := entry.Name()
			if name == sessionBaseName || strings.HasPrefix(name, trashPrefix) || strings.HasPrefix(name, oldTrashPrefix) {
				add(sessionPath, name, false)
			}
		}
	}
	return locations, errors.Join(outputErr, sessionErr)
}

func openDirectory(path string) (*os.File, error) {
	fd, err := unix.Open(path, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, &os.PathError{Op: "open directory", Path: path, Err: err}
	}
	return os.NewFile(uintptr(fd), path), nil
}

func ownedRegular(stat unix.Stat_t) bool {
	return stat.Mode&unix.S_IFMT == unix.S_IFREG && stat.Uid == uint32(os.Getuid())
}

func optionalMetadata(base *os.File, name string) ([]byte, error) {
	fd, err := unix.Openat(int(base.Fd()), name, unix.O_RDONLY|unix.O_NONBLOCK|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if errors.Is(err, unix.ENOENT) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("open %s: %w", name, err)
	}
	file := os.NewFile(uintptr(fd), name)
	defer file.Close()
	var stat unix.Stat_t
	if err := unix.Fstat(fd, &stat); err != nil {
		return nil, fmt.Errorf("stat %s: %w", name, err)
	}
	if !ownedRegular(stat) {
		return nil, fmt.Errorf("%s is not an owned regular file", name)
	}
	data, err := io.ReadAll(io.LimitReader(file, metadataLimit+1))
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", name, err)
	}
	if len(data) > metadataLimit {
		return nil, fmt.Errorf("%s exceeds the metadata size limit", name)
	}
	return data, nil
}

func singleFlag(args []string, flag string) (string, error) {
	var result string
	for _, arg := range args {
		if value, ok := strings.CutPrefix(arg, flag+"="); ok {
			if result != "" || value == "" {
				return "", fmt.Errorf("server/cmdline must contain exactly one nonempty %s argument", flag)
			}
			result = value
		}
	}
	if result == "" {
		return "", fmt.Errorf("server/cmdline is missing %s", flag)
	}
	return result, nil
}

func serverMetadata(base *os.File, path string) (workspace string, pid int, err error) {
	fd, err := unix.Openat(int(base.Fd()), "server", unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if errors.Is(err, unix.ENOENT) {
		return "", 0, nil
	}
	if err != nil {
		return "", 0, fmt.Errorf("open server metadata: %w", err)
	}
	server := os.NewFile(uintptr(fd), filepath.Join(path, "server"))
	defer server.Close()

	cmdline, err := optionalMetadata(server, "cmdline")
	if err != nil {
		return "", 0, err
	}
	if cmdline != nil {
		args := strings.Split(strings.TrimSuffix(string(cmdline), "\x00"), "\x00")
		for _, arg := range args {
			if arg == "" {
				return "", 0, errors.New("server/cmdline contains an empty argument")
			}
		}
		recordedBase, err := singleFlag(args, "--output_base")
		if err != nil {
			return "", 0, err
		}
		if recordedBase != path {
			return "", 0, fmt.Errorf("server/cmdline records a different output base %q", recordedBase)
		}
		workspace, err = singleFlag(args, "--workspace_directory")
		if err != nil {
			return "", 0, err
		}
	}
	recordedPID, err := optionalMetadata(server, "server.pid.txt")
	if err != nil {
		return "", 0, err
	}
	if recordedPID != nil {
		pid, err = strconv.Atoi(strings.TrimSpace(string(recordedPID)))
		if err != nil || pid < 1 {
			return "", 0, errors.New("invalid server.pid.txt")
		}
	}
	return workspace, pid, nil
}

func workspaceProvenance(base *os.File, location baseLocation, cmdlineWorkspace string) (string, error) {
	workspace := cmdlineWorkspace
	readme, err := optionalMetadata(base, "README")
	if err != nil {
		return "", err
	}
	if readme != nil {
		line, _, _ := bytes.Cut(readme, []byte("\n"))
		path, ok := strings.CutPrefix(strings.TrimSuffix(string(line), "\r"), "WORKSPACE: ")
		if !ok || path == "" {
			return "", errors.New("README has no WORKSPACE record")
		}
		if workspace != "" && path != workspace {
			return "", errors.New("workspace records disagree")
		}
		workspace = path
	}
	marker, err := optionalMetadata(base, "DO_NOT_BUILD_HERE")
	if err != nil {
		return "", err
	}
	if marker != nil {
		path := string(marker)
		if path == "" || (workspace != "" && path != workspace) {
			return "", errors.New("workspace records disagree or marker is empty")
		}
		workspace = path
	}
	if !filepath.IsAbs(workspace) || filepath.Clean(workspace) != workspace || strings.ContainsRune(workspace, 0) {
		return "", errors.New("no canonical absolute workspace path in metadata")
	}
	if location.hashed && fmt.Sprintf("%x", md5.Sum([]byte(workspace))) != filepath.Base(location.path) {
		return "", errors.New("workspace does not match the hashed base name")
	}
	return workspace, nil
}

func inspectBase(location baseLocation, host hostState) baseFinding {
	finding := baseFinding{location: location, verdict: review}
	set := func(verdict verdict, reason string) baseFinding {
		finding.verdict, finding.reason = verdict, reason
		return finding
	}
	if mount := host.mountUnder(location.path); mount != "" {
		return set(review, "contains a mount at "+mount)
	}
	base, err := openDirectory(location.path)
	if err != nil {
		return set(review, err.Error())
	}
	defer base.Close()
	var stat unix.Stat_t
	if err := unix.Fstat(int(base.Fd()), &stat); err != nil {
		return set(review, err.Error())
	}
	if stat.Uid != uint32(os.Getuid()) {
		return set(review, "directory is owned by a different user")
	}
	finding.identity = fileIdentity(stat)
	resolved, err := filepath.EvalSymlinks(location.path)
	if err != nil || resolved != location.path {
		return set(review, "output base path changed or uses a symlink")
	}

	name := filepath.Base(location.path)
	if strings.HasPrefix(name, oldTrashPrefix) {
		return set(review, "quarantine from an earlier implementation")
	}
	if strings.HasPrefix(name, trashPrefix) {
		if _, err := inspectTrash(base, location.hashed); err != nil {
			return set(review, err.Error())
		}
		return set(candidate, "incomplete deletion from an earlier run")
	}

	var lock unix.Stat_t
	if err := unix.Fstatat(int(base.Fd()), "lock", &lock, unix.AT_SYMLINK_NOFOLLOW); err != nil {
		return set(review, fmt.Sprintf("inspect Bazel lock: %v", err))
	}
	if !ownedRegular(lock) || lock.Nlink != 1 {
		return set(review, "Bazel lock is not a singly linked owned regular file")
	}
	cmdlineWorkspace, pid, err := serverMetadata(base, location.path)
	if err != nil {
		return set(review, err.Error())
	}
	finding.workspace, err = workspaceProvenance(base, location, cmdlineWorkspace)
	if err != nil {
		return set(review, err.Error())
	}
	if host.liveBases[location.path] {
		return set(keep, "Bazel process is using this output base")
	}
	if err := host.unreadablePID[pid]; err != nil {
		return set(review, fmt.Sprintf("cannot inspect recorded server PID %d: %v", pid, err))
	}

	if within(finding.workspace, location.path) {
		return set(review, "workspace lies inside the output base")
	}
	workspaceStat, err := os.Lstat(finding.workspace)
	if errors.Is(err, os.ErrNotExist) {
		return set(candidate, "workspace is absent")
	}
	if err != nil {
		return set(review, fmt.Sprintf("inspect workspace: %v", err))
	}
	resolved, err = filepath.EvalSymlinks(finding.workspace)
	if errors.Is(err, os.ErrNotExist) && workspaceStat.IsDir() {
		if _, freshErr := os.Lstat(finding.workspace); errors.Is(freshErr, os.ErrNotExist) {
			return set(candidate, "workspace is absent")
		}
	}
	if err != nil || resolved != finding.workspace {
		return set(review, "workspace path changed or uses a symlink")
	}
	if finding.workspace != "/tmp" && within(finding.workspace, "/tmp") {
		return set(candidate, "workspace is under /tmp")
	}
	finding.waitsForWorkspace = true
	return set(keep, "workspace still exists")
}
