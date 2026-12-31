package supervision

import (
	"context"
	"errors"
	"flag"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestCommandSocketRejectsOtherProcess(t *testing.T) {
	path := filepath.Join(t.TempDir(), "s")
	listener, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() {
		done <- (CommandTimeouts{Startup: 2 * time.Second, Message: time.Second, Fence: 3 * time.Second}).ServeCommands(ctx, listener, nil, "", os.Getppid)
	}()
	defer func() {
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
	}()
	conn, err := net.DialUnix("unix", nil, listener.Addr().(*net.UnixAddr))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if err := conn.SetReadDeadline(time.Now().Add(2 * time.Second)); err != nil {
		t.Fatal(err)
	}
	var message [1]byte
	if _, err := conn.Read(message[:]); err != io.EOF {
		t.Fatalf("unauthenticated connection read = %v, want EOF without sending a request", err)
	}
}

func TestCommandTimeoutArgs(t *testing.T) {
	want := CommandTimeouts{Startup: 41 * time.Second, Message: 250 * time.Millisecond, Fence: 2 * time.Minute}
	args := want.Args()
	for _, test := range []struct {
		name  string
		args  []string
		valid bool
	}{
		{"configured", args, true},
		{"missing startup", args[2:], false},
		{"missing message", append(append([]string(nil), args[:2]...), args[4:]...), false},
		{"missing fence", args[:4], false},
	} {
		t.Run(test.name, func(t *testing.T) {
			var got CommandTimeouts
			flags := flag.NewFlagSet("command-helper", flag.ContinueOnError)
			got.BindFlags(flags)
			if err := flags.Parse(test.args); err != nil {
				t.Fatal(err)
			}
			if err := got.Validate(); (err == nil) != test.valid {
				t.Fatalf("command timeout args %q: validation error = %v, want valid=%t", test.args, err, test.valid)
			}
			if test.valid && got != want {
				t.Fatalf("parsed %+v, want %+v", got, want)
			}
		})
	}
}

func TestCommandDeadlines(t *testing.T) {
	d := CommandTimeouts{Startup: 15 * time.Millisecond, Message: 25 * time.Millisecond, Fence: 37 * time.Second}
	listener, err := net.ListenUnix("unix", &net.UnixAddr{Name: filepath.Join(t.TempDir(), "s"), Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	peer, err := net.DialUnix("unix", nil, listener.Addr().(*net.UnixAddr))
	if err != nil {
		t.Fatal(err)
	}
	defer peer.Close()
	conn, err := listener.AcceptUnix()
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if err := conn.SetWriteBuffer(4096); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	err = d.writeCommandReply(conn, commandReply{Error: strings.Repeat("x", 128<<10)})
	if !errors.Is(err, os.ErrDeadlineExceeded) || time.Since(start) > 2*time.Second {
		t.Fatalf("blocked reply: %v after %v", err, time.Since(start))
	}
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	_, err = d.sendHelperCommand(ctx, conn, CommandConfig{}, CommandFiles{Stdout: os.Stdout, Stderr: os.Stderr})
	if !errors.Is(err, os.ErrDeadlineExceeded) || ctx.Err() != nil {
		t.Fatalf("stalled helper: %v, parent: %v", err, ctx.Err())
	}
	before := time.Now()
	err = d.stopOwnedCommand(func(ctx context.Context) error {
		deadline, ok := ctx.Deadline()
		if !ok || deadline.Before(before.Add(d.Fence)) || deadline.After(time.Now().Add(d.Fence)) {
			t.Fatalf("unexpected fence deadline %v", deadline)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
