package main

import (
	"context"
	"os"
	"regexp"
	"strings"
	"testing"

	bbspb "github.com/buildbuddy-io/buildbuddy/proto/buildbuddy_service"
	executionpb "github.com/buildbuddy-io/buildbuddy/proto/execution_stats"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/types/known/anypb"
)

type executionRunnerServer struct {
	bbspb.UnimplementedBuildBuddyServiceServer
	response *executionpb.GetExecutionResponse
	requests []*executionpb.GetExecutionRequest
}

func (s *executionRunnerServer) GetExecution(_ context.Context, req *executionpb.GetExecutionRequest) (*executionpb.GetExecutionResponse, error) {
	s.requests = append(s.requests, req)
	return s.response, nil
}

// testdata/get_execution_runner.json: three executions of split_proof run 2ad4f6ce
// (2026-12-01) from GetExecution with inlineExecuteResponse, trimmed to the metadata.
func capturedExecutions(t *testing.T) *executionpb.GetExecutionResponse {
	t.Helper()
	raw, err := os.ReadFile("testdata/get_execution_runner.json")
	if err != nil {
		t.Fatal(err)
	}
	response := &executionpb.GetExecutionResponse{}
	// The capture carries fields newer than the pinned protos (vmMetrics).
	if err := (protojson.UnmarshalOptions{DiscardUnknown: true}).Unmarshal(raw, response); err != nil {
		t.Fatal(err)
	}
	return response
}

func TestExecutionRunnerSummary(t *testing.T) {
	server := &executionRunnerServer{response: capturedExecutions(t)}
	startBuildBuddyTestServer(t, server)
	setJSONOutput(t, false)

	cmd := executionCmd()
	output, err := captureStdout(t, func() error { return cmd.RunE(cmd, []string{"inv"}) })
	if err != nil {
		t.Fatal(err)
	}
	if len(server.requests) != 1 || !server.requests[0].GetInlineExecuteResponse() {
		t.Fatalf("requests = %v, want one with inline_execute_response", server.requests)
	}
	for _, want := range []string{
		// Resumed from a snapshot saved 2026-11-30 22:04:52 by a task on the same host.
		"warm snap=6.6h host=sjc-prod-r2207m05vm4xpa",
		"queue=0.1s setup=0.6s fetch=0.5s exec=59.4s upload=0.5s",
		// Booted cold and saved a local snapshot.
		"cold saved-local host=gke-prod-dtib7-spot-executor-c2-001d2ca7-jhcq",
		"queue=0.1s setup=2.7s fetch=2.3s exec=6.3s upload=0.0s",
		// Firecracker failed to start: no VMMetadata, and task_number 1 says nothing.
		"code=14 start machine",
	} {
		if !strings.Contains(string(output), want) {
			t.Errorf("output lacks %q:\n%s", want, output)
		}
	}
	if strings.Contains(string(output), "task=1") {
		t.Errorf("Firecracker task_number reported as a runner verdict:\n%s", output)
	}
}

func TestExecutionRunnerFullMetadata(t *testing.T) {
	startBuildBuddyTestServer(t, &executionRunnerServer{response: capturedExecutions(t)})
	setJSONOutput(t, false)

	cmd := executionCmd()
	if err := cmd.Flags().Set("runner", "true"); err != nil {
		t.Fatal(err)
	}
	output, err := captureStdout(t, func() error { return cmd.RunE(cmd, []string{"inv"}) })
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`"lastExecutedTask"`, `"executorHostname"`, `"runnerMetadata"`} {
		if !strings.Contains(string(output), want) {
			t.Errorf("--runner output lacks %s", want)
		}
	}
	// protojson deliberately varies whitespace after a colon across builds.
	if !regexp.MustCompile(`"savedLocalSnapshot"\s*:\s*true`).Match(output) {
		t.Errorf("--runner output lacks savedLocalSnapshot=true:\n%s", output)
	}
}

func TestReusedRunnerTaskNumber(t *testing.T) {
	aux, err := anypb.New(&executionpb.ExecutionAuxiliaryMetadata{
		IsolationType:    "docker",
		ExecutorHostname: "kvm-vm-worker",
		RunnerMetadata:   &executionpb.RunnerMetadata{TaskNumber: 3},
	})
	if err != nil {
		t.Fatal(err)
	}
	ex := &executionpb.Execution{}
	if err := protojson.Unmarshal([]byte(`{"executeResponse":{"result":{"executionMetadata":{}}}}`), ex); err != nil {
		t.Fatal(err)
	}
	md := ex.GetExecuteResponse().GetResult().GetExecutionMetadata()
	md.AuxiliaryMetadata = append(md.AuxiliaryMetadata, aux)
	r, err := runnerMetadata(ex)
	if err != nil {
		t.Fatal(err)
	}
	if got := r.summary(ex.GetExecutedActionMetadata()); got != "warm task=3 host=kvm-vm-worker" {
		t.Errorf("summary = %q", got)
	}
}
