package native

import (
	"errors"
	"testing"
	"testing/synctest"
	"time"

	"github.com/agentydragon/ducktape/agentplane/env/runtime/execution/testing/limitstest"
)

func TestCallerOwnedProcesses(t *testing.T) {
	server := newTestServer(t)
	defer server.Close()
	owner := Attribution{IdentityUID: "test-owner"}
	first, err := server.Processes(owner)
	if err != nil {
		t.Fatal(err)
	}
	start := StartRequest{Argv: []string{"/bin/sh", "-c", "printf out; printf err >&2; exit 7"}, Cwd: "file:///tmp"}
	id, page, err := first.Start(t.Context(), start, time.Minute, OutputRequest{Wait: new(5 * time.Second)})
	if err != nil || !page.Closed || page.ExitCode == nil || *page.ExitCode != 7 || streamText(page, "stdout") != "out" || streamText(page, "stderr") != "err" {
		t.Fatalf("start: %+v, %v", page, err)
	}
	for _, other := range []Attribution{{SessionID: owner.IdentityUID}, {IdentityUID: "other"}} {
		foreign, err := server.Processes(other)
		if err != nil {
			t.Fatal(err)
		}
		if len(foreign.List()) != 0 {
			t.Fatal("foreign process listed")
		}
		_, read := foreign.Read(t.Context(), id, OutputRequest{})
		_, terminate := foreign.Terminate(id)
		for name, err := range map[string]error{"read": read, "write": foreign.Write(t.Context(), id, []byte("x"), false), "signal": foreign.Signal(id), "terminate": terminate, "release": foreign.Release(id)} {
			if !errors.Is(err, ErrUnknownProcess) {
				t.Errorf("foreign %s: %v", name, err)
			}
		}
	}
	second, err := server.Processes(owner)
	if err != nil {
		t.Fatal(err)
	}
	if list := second.List(); len(list) != 1 || list[0].ID != id || !list[0].Closed {
		t.Fatalf("list: %+v", list)
	}
	if err := second.Release(id); err != nil {
		t.Fatal(err)
	}
	if _, err := first.Read(t.Context(), id, OutputRequest{}); !errors.Is(err, ErrUnknownProcess) {
		t.Fatalf("read after release: %v", err)
	}
}

func TestProcessLimitsBeforeLaunch(t *testing.T) {
	owner := Attribution{IdentityUID: "test-owner"}
	server := newTestServer(t)
	defer server.Close()
	r, err := server.Processes(owner)
	if err != nil {
		t.Fatal(err)
	}
	req := StartRequest{Argv: []string{"/bin/true"}, Cwd: "file:///tmp"}
	for _, bad := range []OutputRequest{{MaxBytes: new(int32(0))}, {MaxBytes: new(int32(8193))}, {Wait: new(6 * time.Second)}} {
		if _, _, err := r.Start(t.Context(), req, time.Minute, bad); !errors.Is(err, ErrInvalidRequest) {
			t.Fatalf("start: %v", err)
		}
	}
	if _, _, err := r.Start(t.Context(), req, 2*time.Minute, OutputRequest{}); !errors.Is(err, ErrInvalidRequest) {
		t.Fatalf("idle timeout: %v", err)
	}
	if len(r.List()) != 0 {
		t.Fatal("invalid start launched a process")
	}
}

func TestProcessServiceUsesPreviousLimitName(t *testing.T) {
	limits := limitstest.Native()
	limits.UnaryProcesses, limits.ProcessService = limits.ProcessService, nil
	server, err := NewWithLimits(limits)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = server.Close() })
	processes, err := server.Processes(Attribution{IdentityUID: "test-owner"})
	if err != nil {
		t.Fatal(err)
	}
	if got, want := processes.Limits().GetRetention().AsDuration(), limits.UnaryProcesses.GetRetention().AsDuration(); got != want {
		t.Fatalf("ProcessService retention = %s, want configured %s", got, want)
	}
}

func TestClosedProcessRetention(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		limits := limitstest.Native()
		server := newServer(limits)
		r, err := server.Processes(Attribution{IdentityUID: "test-owner"})
		if err != nil {
			t.Fatal(err)
		}
		session, err := server.OpenSession("")
		if err != nil {
			t.Fatal(err)
		}
		closed := func(table *Session) string {
			id := server.newProcessID()
			p := &process{
				id: id, server: server, session: table, owner: r.caller,
				exited: true, streamsClosed: true, reaped: true,
				chunks: []Chunk{{Stream: "stdout", Data: []byte("out")}}, bytes: 3,
			}
			server.outputBytes.Add(int64(p.bytes))
			table.mu.Lock()
			table.processes[id] = p
			table.mu.Unlock()
			p.mu.Lock()
			p.maybeClose()
			p.mu.Unlock()
			return id
		}
		sessionProcess := closed(session)
		kept := closed(r.table)
		released := closed(r.table)
		if err := r.Release(released); err != nil {
			t.Fatal(err)
		}
		if got := server.outputBytes.Load(); got != 6 {
			t.Fatalf("bytes after explicit release = %d, want 6", got)
		}
		short := limits.ProcessRetention.AsDuration()
		time.Sleep(short)
		synctest.Wait()
		if _, err := session.get(sessionProcess); !errors.Is(err, ErrUnknownProcess) {
			t.Fatalf("session process after retention: %v", err)
		}
		page, err := r.Read(t.Context(), kept, OutputRequest{})
		if err != nil || !page.Closed || streamText(page, "stdout") != "out" {
			t.Fatalf("ProcessService output after session retention: %+v, %v", page, err)
		}
		time.Sleep(limits.ProcessService.Retention.AsDuration() - short)
		synctest.Wait()
		if _, err := r.Read(t.Context(), kept, OutputRequest{}); !errors.Is(err, ErrUnknownProcess) {
			t.Fatalf("ProcessService process after retention: %v", err)
		}
		if got := server.outputBytes.Load(); got != 0 {
			t.Fatalf("bytes after expiry = %d, want 0", got)
		}
	})
}

func TestProcessIdleRefresh(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		server := newServer(limitstest.Native())
		id := server.newProcessID()
		r := &Processes{table: &Session{server: server, processes: map[string]*process{}}, caller: Attribution{IdentityUID: "test-owner"}}
		managed := &blockingRelease{released: make(chan struct{}, 1), unblock: make(chan struct{})}
		close(managed.unblock)
		p := &process{owner: r.caller, managed: managed, server: newServer(limitstest.Native()), idle: time.Second, expires: time.Now().Add(time.Second)}
		r.table.processes[id] = p
		p.idleTimer = time.AfterFunc(p.idle, p.expireIdle)
		time.AfterFunc(500*time.Millisecond, func() {
			if _, err := r.lookup(id); err != nil {
				t.Error(err)
			}
		})
		start := time.Now()
		<-managed.released
		p.mu.Lock()
		reason := p.killReason
		p.mu.Unlock()
		if reason != ExitIdleTimeout {
			t.Fatalf("idle kill reason: %v", reason)
		}
		if elapsed := time.Since(start); elapsed != 1500*time.Millisecond {
			t.Fatalf("released after %v", elapsed)
		}
	})
}

func TestProcessIdleDuringRead(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		server := newServer(limitstest.Native())
		r, err := server.Processes(Attribution{IdentityUID: "test-owner"})
		if err != nil {
			t.Fatal(err)
		}
		id := server.newProcessID()
		managed := &blockingRelease{released: make(chan struct{}, 1), unblock: make(chan struct{})}
		close(managed.unblock)
		p := &process{owner: r.caller, managed: managed, server: server, changed: make(chan struct{}), idle: 2 * time.Second, expires: time.Now().Add(2 * time.Second)}
		r.table.processes[id] = p
		p.idleTimer = time.AfterFunc(p.idle, p.expireIdle)
		// A shorter, overlapping read must not make the longer wait idle.
		time.AfterFunc(time.Second, func() {
			if _, err := r.Read(t.Context(), id, OutputRequest{}); err != nil {
				t.Error(err)
			}
		})
		start := time.Now()
		if _, err := r.Read(t.Context(), id, OutputRequest{Wait: new(5 * time.Second)}); err != nil {
			t.Fatal(err)
		}
		select {
		case <-managed.released:
			t.Fatal("process reaped during the read")
		default:
		}
		<-managed.released
		if elapsed := time.Since(start); elapsed != 7*time.Second {
			t.Fatalf("released after %v, want 5s wait plus 2s idle", elapsed)
		}
	})
}
