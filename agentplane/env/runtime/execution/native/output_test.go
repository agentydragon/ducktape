package native

import (
	"context"
	"errors"
	"net/url"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/agentydragon/ducktape/agentplane/env/runtime/execution/testing/limitstest"
)

func TestStartOutputPage(t *testing.T) {
	server := newTestServer(t)
	defer server.Close()
	session, err := server.OpenSession("")
	if err != nil {
		t.Fatal(err)
	}
	cwd := (&url.URL{Scheme: "file", Path: t.TempDir()}).String()
	if err := session.Start(StartRequest{ProcessID: "p", Argv: []string{"/bin/sh", "-c", "printf marker-out; printf marker-err >&2; exit 7"}, Cwd: cwd}); err != nil {
		t.Fatal(err)
	}
	page, err := session.ReadPage(t.Context(), "p", PageRequest{MaxBytes: 64, Wait: 5 * time.Second, WaitForClose: true})
	if err != nil || !page.Closed || !page.Exited || page.ExitCode == nil || *page.ExitCode != 7 ||
		string(page.Stdout) != "marker-out" || string(page.Stderr) != "marker-err" || page.More {
		t.Fatalf("start output = %+v, %v", page, err)
	}
}

func pageFixture(maxBytes int32) (*Session, *process) {
	limits := limitstest.Native()
	limits.MaxOutputBytesPerProcess = &maxBytes
	server := newServer(limits)
	p := &process{server: server, changed: make(chan struct{})}
	return &Session{server: server, processes: map[string]*process{"p": p}}, p
}

func feedOutput(p *process, stream, data string) {
	var wg sync.WaitGroup
	wg.Add(1)
	p.readPipe(stream, strings.NewReader(data), &wg)
}

func TestOutputPageByteCursor(t *testing.T) {
	s, p := pageFixture(8)
	feedOutput(p, "stdout", "abcde")
	feedOutput(p, "stderr", "fgh")
	read := func(offset uint64) OutputPage {
		t.Helper()
		page, err := s.ReadPage(t.Context(), "p", PageRequest{Offset: offset, MaxBytes: 3})
		if err != nil {
			t.Fatal(err)
		}
		return page
	}
	first := read(0)
	if string(first.Stdout) != "abc" || first.NextOffset != 3 || !first.More {
		t.Fatalf("first page = %+v", first)
	}
	second := read(first.NextOffset)
	if string(second.Stdout) != "de" || string(second.Stderr) != "f" || second.NextOffset != 6 || !second.More {
		t.Fatalf("split page = %+v", second)
	}
	feedOutput(p, "stdout", "i")
	lagged := read(first.NextOffset)
	if lagged.SkippedBytes != 2 || string(lagged.Stderr) != "fgh" || lagged.NextOffset != 8 || !lagged.More {
		t.Fatalf("after eviction = %+v", lagged)
	}
	last := read(lagged.NextOffset)
	if last.More || string(last.Stdout) != "i" || last.NextOffset != 9 || last.SkippedBytes != 0 {
		t.Fatalf("last page = %+v", last)
	}
}

func TestOutputPageWait(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, p := pageFixture(8)
		start := time.Now()
		time.AfterFunc(2*time.Millisecond, func() { feedOutput(p, "stdout", "x") })
		time.AfterFunc(4*time.Millisecond, func() { feedOutput(p, "stderr", "y") })
		page, err := s.ReadPage(t.Context(), "p", PageRequest{MaxBytes: 3, Wait: 5 * time.Millisecond, WaitForClose: true})
		if err != nil || time.Since(start) != 5*time.Millisecond || string(page.Stdout) != "x" || string(page.Stderr) != "y" || page.Closed {
			t.Fatalf("partial start after %v = %+v, %v", time.Since(start), page, err)
		}
		start = time.Now()
		time.AfterFunc(time.Millisecond, func() { feedOutput(p, "stdout", "z") })
		page, err = s.ReadPage(t.Context(), "p", PageRequest{MaxBytes: 3, Offset: page.NextOffset, Wait: time.Second})
		if err != nil || time.Since(start) != time.Millisecond || string(page.Stdout) != "z" {
			t.Fatalf("first output after %v = %+v, %v", time.Since(start), page, err)
		}
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		time.AfterFunc(time.Millisecond, cancel)
		if _, err := s.ReadPage(ctx, "p", PageRequest{Offset: page.NextOffset, MaxBytes: 3, Wait: time.Second}); !errors.Is(err, context.Canceled) {
			t.Fatalf("cancel read: %v", err)
		}
	})
}

func TestStartOutputBudget(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, p := pageFixture(8)
		start := time.Now()
		time.AfterFunc(time.Millisecond, func() { feedOutput(p, "pty", "abcd") })
		page, err := s.ReadPage(t.Context(), "p", PageRequest{MaxBytes: 3, Wait: time.Second, WaitForClose: true})
		if err != nil || time.Since(start) != time.Millisecond || string(page.PTY) != "abc" || !page.More || page.Closed {
			t.Fatalf("full page after %v = %+v, %v", time.Since(start), page, err)
		}
	})
}

func TestOutputPageRejectsInvalidRequests(t *testing.T) {
	s, _ := pageFixture(8)
	for _, req := range []PageRequest{
		{MaxBytes: 0},
		{MaxBytes: int(s.server.limits.GetMaxReadBytes()) + 1},
		{MaxBytes: 1, Wait: -time.Second},
		{MaxBytes: 1, Offset: 1},
	} {
		if _, err := s.ReadPage(t.Context(), "p", req); !errors.Is(err, ErrInvalidRequest) {
			t.Errorf("read %+v: %v, want invalid request", req, err)
		}
	}
}
