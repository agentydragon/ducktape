package vsock

import (
	"bufio"
	"context"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// An empty reply leaves the peer waiting for Dial to close the socket.
func dialWithReply(t *testing.T, reply string, timeout time.Duration) (net.Conn, error) {
	t.Helper()
	socketPath := filepath.Join(t.TempDir(), "vsock.sock")
	listener, err := net.Listen("unix", socketPath)
	if err != nil {
		t.Fatal(err)
	}

	done := make(chan struct{})
	go func() {
		defer close(done)
		peer, err := listener.Accept()
		if err != nil {
			t.Error(err)
			return
		}
		defer peer.Close()
		if err := peer.SetDeadline(time.Now().Add(2 * time.Second)); err != nil {
			t.Error(err)
			return
		}
		reader := bufio.NewReader(peer)
		request, err := reader.ReadString('\n')
		if err != nil || request != "CONNECT 1234\n" {
			t.Errorf("vsock request = %q, %v", request, err)
			return
		}
		if reply == "" {
			if _, err := reader.ReadByte(); !errors.Is(err, io.EOF) {
				t.Errorf("read after CONNECT = %v, want EOF", err)
			}
			return
		}
		if _, err := io.WriteString(peer, reply); err != nil {
			t.Error(err)
		}
	}()

	ctx, cancel := context.WithTimeout(t.Context(), timeout)
	defer cancel()
	conn, err := Dial(ctx, socketPath, 1234)
	listener.Close()
	<-done
	if conn != nil {
		t.Cleanup(func() { conn.Close() })
	}
	return conn, err
}

func TestDialPreservesBytesAfterHandshake(t *testing.T) {
	for _, port := range []string{"9876", "4294967295", strings.Repeat("0", maxHandshakeBytes-len("OK 1\n")) + "1"} {
		t.Run(port, func(t *testing.T) {
			const payload = "HTTP/2 preface"
			conn, err := dialWithReply(t, "OK "+port+"\n"+payload, time.Second)
			if err != nil {
				t.Fatal(err)
			}
			preface := make([]byte, len(payload))
			if _, err := io.ReadFull(conn, preface); err != nil {
				t.Fatal(err)
			}
			if string(preface) != payload {
				t.Fatalf("post-handshake bytes = %q, want %q", preface, payload)
			}
		})
	}
}

func TestDialHandshakeHonorsContextDeadline(t *testing.T) {
	_, err := dialWithReply(t, "", 30*time.Millisecond)
	if !errors.Is(err, context.DeadlineExceeded) && !errors.Is(err, net.ErrClosed) && !errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatalf("Dial error = %v, want a context deadline", err)
	}
}

func TestDialRejectsMalformedOKResponse(t *testing.T) {
	for _, line := range []string{"ERR 1234", "OK ", "OK host", "OK +1", "OK 1_0", "OK 1 ", "OK 4294967296"} {
		t.Run(line, func(t *testing.T) {
			_, err := dialWithReply(t, line+"\n", time.Second)
			if err == nil || !strings.Contains(err.Error(), "rejected port") {
				t.Fatalf("Dial error = %v, want handshake rejection", err)
			}
		})
	}
}

func TestDialBoundsUnterminatedHandshake(t *testing.T) {
	reply := "OK " + strings.Repeat("0", maxHandshakeBytes-len("OK "))
	_, err := dialWithReply(t, reply, time.Second)
	if err == nil || !strings.Contains(err.Error(), "handshake exceeded") {
		t.Fatalf("Dial error = %v, want handshake size limit", err)
	}
}
