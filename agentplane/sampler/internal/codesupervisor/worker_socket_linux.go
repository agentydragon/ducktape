//go:build linux

package codesupervisor

import (
	"net"
	"os"

	"golang.org/x/sys/unix"
)

// workerSocket supplies a supervisor connection and the file to pass through
// exec.Cmd.ExtraFiles. Both originals are close-on-exec.
func workerSocket() (net.Conn, *os.File, error) {
	fds, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_STREAM|unix.SOCK_CLOEXEC, 0)
	if err != nil {
		return nil, nil, err
	}
	parent := os.NewFile(uintptr(fds[0]), "supervisor-socket")
	defer parent.Close()
	child := os.NewFile(uintptr(fds[1]), "worker-socket")
	conn, err := net.FileConn(parent)
	if err != nil {
		_ = child.Close()
		return nil, nil, err
	}
	return conn, child, nil
}
