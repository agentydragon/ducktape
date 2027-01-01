package typedbackend

import (
	"context"
	"errors"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	process "github.com/agentydragon/ducktape/agentplane/controlplane/environments/api/processpb"
	backend "github.com/agentydragon/ducktape/agentplane/env/api/processbackendpb"
	"github.com/agentydragon/ducktape/agentplane/testing/grpcserver"
	"google.golang.org/genproto/googleapis/rpc/errdetails"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/durationpb"

	pb "github.com/agentydragon/ducktape/agentplane/env/api/executorpb"
	"github.com/agentydragon/ducktape/agentplane/env/runtime/execution/native"
	"github.com/agentydragon/ducktape/agentplane/env/runtime/execution/testing/limitstest"
)

func TestCloseFileMarksUnknownHandle(t *testing.T) {
	core, err := native.NewWithLimits(limitstest.Native())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = core.Close() })
	scope := &pb.ExecutionScope{Attribution: &pb.ExecutionScope_IdentityUid{IdentityUid: "test-identity"}}
	session, err := core.OpenAttributedSession(attribution(scope), "")
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "sample")
	if err := os.WriteFile(path, []byte("hello"), 0600); err != nil {
		t.Fatal(err)
	}
	server := New(core, nil)
	ctx := context.Background()
	opened, err := server.OpenFile(ctx, &pb.OpenFileRequest{Scope: scope, ExecutionSessionId: session.ID(), RequestId: "open", HandleId: "test-handle", Path: (&url.URL{Scheme: "file", Path: path}).String()})
	if err != nil || opened.GetStatus().GetOutcome() != pb.ExecutionStatus_OUTCOME_COMPLETED {
		t.Fatalf("open file = %v, %v", opened, err)
	}
	closeHandle := func() *pb.ExecutionStatus {
		t.Helper()
		response, err := server.CloseFile(ctx, &pb.CloseFileRequest{Scope: scope, ExecutionSessionId: session.ID(), RequestId: "close", HandleId: "test-handle"})
		if err != nil {
			t.Fatal(err)
		}
		return response.GetStatus()
	}
	if status := closeHandle(); status.GetOutcome() != pb.ExecutionStatus_OUTCOME_COMPLETED || status.UpstreamCode != nil {
		t.Fatalf("first close = %v", status)
	}
	if status := closeHandle(); status.GetOutcome() != pb.ExecutionStatus_OUTCOME_REJECTED || status.GetUpstreamCode() != UnknownFileCode {
		t.Fatalf("second close = %v, want rejection with UnknownFileCode", status)
	}
}

func TestStartRejectsDefaultExcludes(t *testing.T) {
	core, err := native.NewWithLimits(limitstest.Native())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = core.Close() })
	scope := &pb.ExecutionScope{Attribution: &pb.ExecutionScope_IdentityUid{IdentityUid: "test-identity"}}
	session, err := core.OpenAttributedSession(attribution(scope), "")
	if err != nil {
		t.Fatal(err)
	}
	response, err := New(core, nil).StartProcess(t.Context(), &pb.StartProcessRequest{
		Scope: scope, ExecutionSessionId: session.ID(), ProcessId: "p", Argv: []string{"/bin/true"}, Cwd: "file:///tmp",
		EnvironmentPolicy: &pb.ExecutionEnvironmentPolicy{Inherit: "none", IgnoreDefaultExcludes: false},
	})
	if err != nil || response.GetStatus().GetOutcome() != pb.ExecutionStatus_OUTCOME_REJECTED || !strings.Contains(response.GetStatus().GetMessage(), "ignore_default_excludes") {
		t.Fatalf("start = %v, %v", response, err)
	}
}

func TestProcessLimitErrors(t *testing.T) {
	limits := limitstest.Native()
	limits.UnaryProcesses.MaxIdleTimeout = durationpb.New(900 * time.Second)
	core, err := native.NewWithLimits(limits)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = core.Close() })
	r, err := core.Processes(native.Attribution{IdentityUID: "test-caller"})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		idle time.Duration
		page native.OutputRequest
		want native.LimitError
	}{
		{1000 * time.Second, native.OutputRequest{}, native.LimitError{Field: "idle_timeout", Maximum: "900s"}},
		{time.Minute, native.OutputRequest{Wait: new(6 * time.Second)}, native.LimitError{Field: "wait", Maximum: "5s"}},
		{time.Minute, native.OutputRequest{MaxBytes: new(int32(8193))}, native.LimitError{Field: "max_bytes", Maximum: "8192"}},
	} {
		req := native.StartRequest{Cwd: "file:///tmp", Argv: []string{"/bin/true"}}
		_, _, err := r.Start(t.Context(), req, tc.idle, tc.page)
		var limit *native.LimitError
		st := status.Convert(processError(err))
		if st.Code() != codes.InvalidArgument || !errors.As(err, &limit) || *limit != tc.want {
			t.Fatalf("start: %v, want INVALID_ARGUMENT with %+v", err, tc.want)
		}
		if len(st.Details()) != 1 {
			t.Fatalf("details: %v", st.Details())
		}
		detail, _ := st.Details()[0].(*errdetails.BadRequest)
		violations := detail.GetFieldViolations()
		if len(violations) != 1 || violations[0].Field != tc.want.Field || !strings.Contains(violations[0].Description, tc.want.Maximum) {
			t.Errorf("field violations: %v, want %+v", violations, tc.want)
		}
	}
}

func TestProcessStartEnvironment(t *testing.T) {
	core, err := native.NewWithLimits(limitstest.Native())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = core.Close() })
	t.Setenv("TEST_PROCESS_OMITTED", "ambient")
	t.Setenv("TEST_PROCESS_KEY_SECRET_TOKEN", "ambient")
	server := &ProcessServer{Native: core}
	response, err := server.StartProcess(t.Context(), &backend.StartProcessRequest{
		Environment: map[string]string{"TEST_PROCESS_KEY_SECRET_TOKEN": "configured"},
		Scope:       &pb.ExecutionScope{Attribution: &pb.ExecutionScope_IdentityUid{IdentityUid: "test-caller"}},
		Request: &process.StartProcessRequest{
			Cwd: "file:///tmp", Argv: []string{"/bin/sh", "-c", `printf "%s:%s" "$TEST_PROCESS_KEY_SECRET_TOKEN" "$TEST_PROCESS_OMITTED"`},
			IdleTimeout: durationpb.New(time.Minute), Wait: durationpb.New(5 * time.Second),
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	out := response.Response.Output
	if !out.Closed || out.ExitCode == nil || *out.ExitCode != 0 || out.GetStdout() != "configured:" {
		t.Fatalf("child environment mismatches: %v", out)
	}
}

func TestProcessStartRefusals(t *testing.T) {
	launches := 0
	launch := func(context.Context, *exec.Cmd, bool) (native.ManagedCommand, error) {
		launches++
		return nil, errors.New("lost launch reply")
	}
	core, err := native.NewWithLauncher(limitstest.Native(), launch, time.Second, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = core.Close() })
	server := &ProcessServer{Native: core}
	scope := &pb.ExecutionScope{Attribution: &pb.ExecutionScope_IdentityUid{IdentityUid: "test-caller"}}
	dir := t.TempDir()
	cwd := (&url.URL{Scheme: "file", Path: dir}).String()
	start := func(uri string, argv ...string) error {
		_, err := server.StartProcess(t.Context(), &backend.StartProcessRequest{Scope: scope, Request: &process.StartProcessRequest{
			Cwd: uri, Argv: argv, IdleTimeout: durationpb.New(time.Minute),
		}})
		return err
	}
	for _, tc := range []struct {
		cwd    string
		argv   []string
		code   codes.Code
		detail string
	}{
		{cwd + "/missing", []string{"/bin/sh"}, codes.FailedPrecondition, cwd + "/missing"},
		{"file:///bin/sh", []string{"/bin/sh"}, codes.FailedPrecondition, "file:///bin/sh"},
		{cwd, []string{dir + "/no-shell"}, codes.FailedPrecondition, "no-shell"},
		{cwd, []string{"missing-test-command"}, codes.FailedPrecondition, "missing-test-command"},
		{cwd, []string{""}, codes.InvalidArgument, "argv"},
		{cwd, []string{"/bin/sh", "a\x00b"}, codes.InvalidArgument, "argv"},
	} {
		err := start(tc.cwd, tc.argv...)
		if status.Code(err) != tc.code || !strings.Contains(err.Error(), tc.detail) || !strings.Contains(err.Error(), "no process started") {
			t.Errorf("start in %q with %q: %v", tc.cwd, tc.argv, err)
		}
	}
	if launches != 0 {
		t.Errorf("launcher called %d times for invalid starts", launches)
	}
	if err := start(cwd, "/bin/sh"); status.Code(err) != codes.Unknown || strings.Contains(err.Error(), "no process started") {
		t.Fatalf("uncertain launch: %v", err)
	}
}

func TestTextPagesAndBackendReplacement(t *testing.T) {
	core, err := native.NewWithLimits(limitstest.Native())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = core.Close() })
	connect := func(core *native.Server) backend.ProcessBackendServiceClient {
		s := grpc.NewServer()
		backend.RegisterProcessBackendServiceServer(s, &ProcessServer{Native: core})
		return backend.NewProcessBackendServiceClient(grpcserver.ConnectInMemory(t, s))
	}
	client := connect(core)
	scope := &pb.ExecutionScope{Attribution: &pb.ExecutionScope_IdentityUid{IdentityUid: "test-caller"}}
	const uid = "fc578ee3-96ad-4e81-8d32-f203052c4a45"
	start := &process.StartProcessRequest{EnvironmentUid: uid, Cwd: "file:///tmp", IdleTimeout: durationpb.New(time.Minute)}
	read := &process.ReadProcessRequest{EnvironmentUid: uid, Wait: durationpb.New(time.Second)}
	start.Argv = []string{"/bin/sh", "-c", "printf 'abc🙂'; printf ok >&2; exit 7"}
	start.MaxBytes = new(int32(5))
	start.Wait = durationpb.New(time.Second)
	short, err := client.StartProcess(t.Context(), &backend.StartProcessRequest{Scope: scope, Request: start})
	if err != nil {
		t.Fatal(err)
	}
	read.ProcessId = short.GetResponse().GetProcessId()
	page := short.GetResponse().GetOutput()
	stdout, stderr := "", ""
	for {
		stdout += page.GetStdout()
		stderr += page.GetStderr()
		if page.Closed && !page.More {
			break
		}
		read.Offset = page.NextOffset
		result, err := client.ReadProcess(t.Context(), &backend.ReadProcessRequest{Scope: scope, Request: read})
		if err != nil {
			t.Fatal(err)
		}
		page = result.GetResponse().GetOutput()
	}
	if stdout != "abc🙂" || stderr != "ok" || page.GetExitCode() != 7 {
		t.Fatalf("stdout=%q stderr=%q page=%v", stdout, stderr, page)
	}

	if err := core.Close(); err != nil {
		t.Fatal(err)
	}
	replacement, err := native.NewWithLimits(limitstest.Native())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = replacement.Close() })
	client = connect(replacement)
	_, err = client.ReadProcess(t.Context(), &backend.ReadProcessRequest{Scope: scope, Request: read})
	st := status.Convert(err)
	if st.Code() != codes.FailedPrecondition || len(st.Details()) != 1 {
		t.Fatalf("read after replacement: %v", err)
	}
	if _, ok := st.Details()[0].(*process.ExecutorRestarted); !ok {
		t.Fatalf("loss detail: %v", st.Details())
	}
}

func TestOutputWaitForCompleteRune(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const text = "🙂"
		start := time.Now()
		read := func(_ context.Context, _ string, req native.OutputRequest) (native.OutputPage, error) {
			count := 1
			switch req.MinBytes {
			case 0:
			case 2:
				<-time.After(time.Millisecond)
				count = 2
			case 3:
				if *req.Wait != 4*time.Millisecond {
					t.Fatalf("wait reset to %v", *req.Wait)
				}
				<-time.After(2 * time.Millisecond)
				count = len(text)
			default:
				t.Fatalf("unexpected byte threshold %d", req.MinBytes)
			}
			return native.OutputPage{NextOffset: uint64(count), Chunks: []native.Chunk{{Stream: "stdout", Data: []byte(text[:count])}}}, nil
		}
		out, err := readOutput(t.Context(), read, "test-id", native.OutputRequest{Wait: new(5 * time.Millisecond)})
		if err != nil || time.Since(start) != 3*time.Millisecond || out.GetStdout() != text || out.GetNextOffset() != 4 || out.More {
			t.Fatalf("after %v: %v, %v", time.Since(start), out, err)
		}
	})
}

func TestOutputTextByteOffsets(t *testing.T) {
	for _, tc := range []struct {
		data, want string
		more       bool
		consumed   int
	}{
		{"a\xffb", "a�b", false, 3},
		{"\xff\xff", "��", false, 2},
		{"\xe2\x82!", "�!", false, 3},
		{"\xe2\x82", "�", false, 2},
		{"a🙂"[:3], "a", true, 1},
		{"🙂"[:2], "", true, 0},
		{"🙂b"[2:], "��b", false, 3},
	} {
		for _, stream := range []string{"stdout", "stderr"} {
			page := native.OutputPage{Chunks: []native.Chunk{{Stream: stream, Data: []byte(tc.data)}}, NextOffset: 10 + uint64(len(tc.data)), Closed: true, Full: true, More: tc.more}
			out := processOutput(page)
			got := out.GetStdout()
			if stream == "stderr" {
				got = out.GetStderr()
			}
			if got != tc.want || out.NextOffset != 10+int64(tc.consumed) || out.More != tc.more {
				t.Errorf("%s %x: got %v, want %q and %d bytes consumed, more=%v", stream, tc.data, out, tc.want, tc.consumed, tc.more)
			}
		}
	}
}

func TestOutputCursorBeforePartialRune(t *testing.T) {
	page := native.OutputPage{Chunks: []native.Chunk{
		{Stream: "stdout", Data: []byte("abc\xf0")},
		{Stream: "stderr", Data: []byte("err")},
		{Stream: "stdout", Data: []byte{0x9f}},
	}, NextOffset: 18}
	out := processOutput(page)
	if out.GetStdout() != "abc" || out.GetStderr() != "" || out.NextOffset != 13 || !out.More {
		t.Fatalf("interleaved output = %v", out)
	}
}

func TestProcessExitReasonsAndList(t *testing.T) {
	core, err := native.NewWithLimits(limitstest.Native())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = core.Close() })
	server := &ProcessServer{Native: core}
	scope := &pb.ExecutionScope{Attribution: &pb.ExecutionScope_IdentityUid{IdentityUid: "test-caller"}}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	for i, tc := range []struct {
		cmd    string
		reason process.ProcessExitReason
	}{
		{"exit 137", process.ProcessExitReason_PROCESS_EXIT_REASON_EXITED},
		{"kill -KILL $$", process.ProcessExitReason_PROCESS_EXIT_REASON_SIGNAL},
		{"exec /bin/cat", process.ProcessExitReason_PROCESS_EXIT_REASON_TERMINATED},
	} {
		argv := []string{"/bin/sh", "-c", tc.cmd}
		before := time.Now()
		start, err := server.StartProcess(ctx, &backend.StartProcessRequest{Scope: scope, Request: &process.StartProcessRequest{
			Cwd: "file:///tmp", Argv: argv, IdleTimeout: durationpb.New(time.Minute), PipeStdin: true, Wait: durationpb.New(0),
		}})
		if err != nil {
			t.Fatal(err)
		}
		id := start.Response.ProcessId
		if tc.reason == process.ProcessExitReason_PROCESS_EXIT_REASON_TERMINATED {
			if _, err := server.TerminateProcess(ctx, &backend.TerminateProcessRequest{Scope: scope, Request: &process.TerminateProcessRequest{ProcessId: id}}); err != nil {
				t.Fatal(err)
			}
		}
		read, err := server.ReadProcess(ctx, &backend.ReadProcessRequest{Scope: scope, Request: &process.ReadProcessRequest{ProcessId: id, Wait: durationpb.New(5 * time.Second)}})
		if err != nil || read.Response.Output.ExitReason != tc.reason || read.Response.Output.GetExitCode() != 137 {
			t.Fatalf("%s: %v, %v", tc.cmd, read, err)
		}
		list, err := server.ListProcesses(ctx, &backend.ListProcessesRequest{Scope: scope})
		if err != nil || len(list.Response.Processes) != i+1 {
			t.Fatalf("list: %v, %v", list, err)
		}
		row := list.Response.Processes[i]
		if row.ProcessId != id || row.ExitReason != tc.reason || !slices.Equal(row.Argv, argv) || row.StartedAt.AsTime().Before(before) || row.StartedAt.AsTime().After(time.Now()) {
			t.Fatalf("newest row: %v", row)
		}
	}
}
