package typedbackend

import (
	"context"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	process "github.com/agentydragon/ducktape/agentplane/controlplane/environments/api/processpb"
	backend "github.com/agentydragon/ducktape/agentplane/env/api/processbackendpb"
	"github.com/agentydragon/ducktape/agentplane/testing/grpcserver"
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
		if len(page.GetStdoutNonUtf8()) != 0 || len(page.GetStderrNonUtf8()) != 0 {
			t.Fatalf("valid text returned as binary: %v", page)
		}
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
