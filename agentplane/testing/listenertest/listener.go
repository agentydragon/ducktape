// Package listenertest reserves loopback TCP endpoints for startup and failure tests.
package listenertest

import (
	"fmt"
	"net"
	"testing"

	"golang.org/x/sys/unix"
)

// Loopback binds an ephemeral IPv4 TCP port. Tests can close the listener
// earlier or hand it to a server. Cleanup covers failures during setup.
func Loopback(t testing.TB) *net.TCPListener {
	t.Helper()
	listener, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	return listener
}

// InheritedTCP opens a loopback listener and duplicates its descriptor for listener.Open.
// The caller passes the fd: address to Open, which consumes it. The original socket is closed at cleanup.
func InheritedTCP(t testing.TB) (*net.TCPListener, string) {
	t.Helper()
	listener := Loopback(t)
	raw, err := listener.SyscallConn()
	if err != nil {
		t.Fatal(err)
	}
	var fd int
	var dupErr error
	if err := raw.Control(func(original uintptr) {
		fd, dupErr = unix.FcntlInt(original, unix.F_DUPFD_CLOEXEC, 3)
	}); err != nil {
		t.Fatal(err)
	}
	if dupErr != nil {
		t.Fatal(dupErr)
	}
	return listener, fmt.Sprintf("fd:%d", fd)
}

// LoopbackPair returns both ends of a TCP connection over the loopback interface, closed when the test ends.
func LoopbackPair(t *testing.T) (client, server net.Conn) {
	t.Helper()
	listener := Loopback(t)
	defer listener.Close()
	client, err := net.Dial("tcp", listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	server, err = listener.Accept()
	if err != nil {
		_ = client.Close()
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = client.Close()
		_ = server.Close()
	})
	return client, server
}
