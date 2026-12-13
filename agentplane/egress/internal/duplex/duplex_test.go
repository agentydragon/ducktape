package duplex

import (
	"bufio"
	"context"
	"io"
	"net"
	"testing"
	"time"
)

func TestCopyPreservesBufferedBytesAndRelaysAfterHalfClose(t *testing.T) {
	client, left := tcpPair(t)
	server, right := tcpPair(t)
	const query = "\x00\xff"
	const result = "\x80\x00"
	sendThenHalfClose(t, client, query)
	buffered := bufio.NewReader(left)
	if _, err := buffered.Peek(len(query)); err != nil {
		t.Fatal(err)
	}

	done := make(chan error, 1)
	go func() { done <- Copy(t.Context(), Endpoint{Conn: left, Reader: buffered}, Endpoint{Conn: right}) }()
	readUntilEOF(t, server, query)
	sendThenHalfClose(t, server, result)
	readUntilEOF(t, client, result)
	if err := await(t, done); err != nil {
		t.Fatal(err)
	}
}

func TestCancelUnblocksBothReads(t *testing.T) {
	client, left := net.Pipe()
	server, right := net.Pipe()
	for _, conn := range []net.Conn{client, left, server, right} {
		t.Cleanup(func() { _ = conn.Close() })
		_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	reading := make(chan struct{}, 2)
	done := make(chan error, 1)
	go func() {
		done <- Copy(ctx, Endpoint{Conn: left, Reader: readSignal{left, reading}}, Endpoint{Conn: right, Reader: readSignal{right, reading}})
	}()
	await(t, reading)
	await(t, reading)
	cancel()
	if err := await(t, done); err != nil {
		t.Fatal(err)
	}
	readUntilEOF(t, client, "")
	readUntilEOF(t, server, "")
}

type readSignal struct {
	io.Reader
	started chan<- struct{}
}

func (r readSignal) Read(buf []byte) (int, error) {
	r.started <- struct{}{}
	return r.Reader.Read(buf)
}

func sendThenHalfClose(t *testing.T, conn *net.TCPConn, payload string) {
	t.Helper()
	if _, err := io.WriteString(conn, payload); err != nil {
		t.Fatal(err)
	}
	if err := conn.CloseWrite(); err != nil {
		t.Fatal(err)
	}
}

func readUntilEOF(t *testing.T, conn net.Conn, want string) {
	t.Helper()
	got, err := io.ReadAll(conn)
	if err != nil || string(got) != want {
		t.Fatalf("read through EOF: got %x, %v; want %x", got, err, want)
	}
}

func await[T any](t *testing.T, ch <-chan T) T {
	t.Helper()
	select {
	case value := <-ch:
		return value
	case <-time.After(3 * time.Second):
		t.Fatal("relay did not make progress")
		var zero T
		return zero
	}
}

func tcpPair(t *testing.T) (*net.TCPConn, *net.TCPConn) {
	t.Helper()
	listener, err := net.ListenTCP("tcp", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	deadline := time.Now().Add(5 * time.Second)
	_ = listener.SetDeadline(deadline)
	peer, err := net.DialTCP("tcp", nil, listener.Addr().(*net.TCPAddr))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = peer.Close() })
	conn, err := listener.AcceptTCP()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	_ = peer.SetDeadline(deadline)
	_ = conn.SetDeadline(deadline)
	return peer, conn
}
