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
		streamText(page, "stdout") != "marker-out" || streamText(page, "stderr") != "marker-err" || page.More {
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
	if streamText(first, "stdout") != "abc" || first.NextOffset != 3 || !first.More {
		t.Fatalf("first page = %+v", first)
	}
	second := read(first.NextOffset)
	if streamText(second, "stdout") != "de" || streamText(second, "stderr") != "f" || second.NextOffset != 6 || !second.More {
		t.Fatalf("split page = %+v", second)
	}
	feedOutput(p, "stdout", "i")
	lagged := read(first.NextOffset)
	if lagged.SkippedBytes != 2 || streamText(lagged, "stderr") != "fgh" || lagged.NextOffset != 8 || !lagged.More {
		t.Fatalf("after eviction = %+v", lagged)
	}
	last := read(lagged.NextOffset)
	if last.More || streamText(last, "stdout") != "i" || last.NextOffset != 9 || last.SkippedBytes != 0 {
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
		if err != nil || time.Since(start) != 5*time.Millisecond || streamText(page, "stdout") != "x" || streamText(page, "stderr") != "y" || page.Closed {
			t.Fatalf("partial start after %v = %+v, %v", time.Since(start), page, err)
		}
		start = time.Now()
		time.AfterFunc(time.Millisecond, func() { feedOutput(p, "stdout", "z") })
		page, err = s.ReadPage(t.Context(), "p", PageRequest{MaxBytes: 3, Offset: page.NextOffset, Wait: time.Second})
		if err != nil || time.Since(start) != time.Millisecond || streamText(page, "stdout") != "z" {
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

func TestOutputWaitForMinBytes(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, p := pageFixture(8)
		feedOutput(p, "stdout", "a")
		time.AfterFunc(time.Millisecond, func() { feedOutput(p, "stderr", "b") })
		time.AfterFunc(2*time.Millisecond, func() { feedOutput(p, "stdout", "c") })
		start := time.Now()
		page, err := s.ReadPage(t.Context(), "p", PageRequest{MaxBytes: 8, MinBytes: 2, Offset: 1, Wait: time.Second})
		if err != nil || time.Since(start) != 2*time.Millisecond || page.NextOffset != 3 || len(page.Chunks) != 2 {
			t.Fatalf("after %v: %+v, %v", time.Since(start), page, err)
		}
	})
}

func streamText(page OutputPage, stream string) string {
	var b strings.Builder
	for _, c := range page.Chunks {
		if c.Stream == stream {
			b.Write(c.Data)
		}
	}
	return b.String()
}

func TestStartOutputBudget(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, p := pageFixture(8)
		start := time.Now()
		time.AfterFunc(time.Millisecond, func() { feedOutput(p, "pty", "abcd") })
		page, err := s.ReadPage(t.Context(), "p", PageRequest{MaxBytes: 3, Wait: time.Second, WaitForClose: true})
		if err != nil || time.Since(start) != time.Millisecond || streamText(page, "pty") != "abc" || !page.More || page.Closed {
			t.Fatalf("full page after %v = %+v, %v", time.Since(start), page, err)
		}
	})
}

func TestStartMoreAtChunkBoundary(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, p := pageFixture(8)
		feedOutput(p, "stdout", "abc")
		time.AfterFunc(time.Millisecond, func() { feedOutput(p, "stderr", "d") })
		start := PageRequest{MaxBytes: 3, Wait: time.Second, WaitForClose: true}
		first, err := s.ReadPage(t.Context(), "p", start)
		if err != nil || !first.More || first.NextOffset != 3 || streamText(first, "stdout") != "abc" {
			t.Fatalf("start page = %+v, %v", first, err)
		}
		next, err := s.ReadPage(t.Context(), "p", PageRequest{Offset: first.NextOffset, MaxBytes: 1})
		if err != nil || next.More || next.NextOffset != 4 || streamText(next, "stderr") != "d" {
			t.Fatalf("remaining byte = %+v, %v", next, err)
		}
	})
}

func TestStartExactPageAtDeadline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, p := pageFixture(8)
		feedOutput(p, "stdout", "abc")
		before := time.Now()
		req := PageRequest{MaxBytes: 3, Wait: time.Millisecond, WaitForClose: true}
		page, err := s.ReadPage(t.Context(), "p", req)
		if err != nil || page.More || page.NextOffset != 3 || time.Since(before) != req.Wait {
			t.Fatalf("start page after %v = %+v, %v", time.Since(before), page, err)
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
