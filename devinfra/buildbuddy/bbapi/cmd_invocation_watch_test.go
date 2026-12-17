package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	aclpb "github.com/buildbuddy-io/buildbuddy/proto/acl"
	commonpb "github.com/buildbuddy-io/buildbuddy/proto/api/v1/common"
	bbspb "github.com/buildbuddy-io/buildbuddy/proto/buildbuddy_service"
	eventlogpb "github.com/buildbuddy-io/buildbuddy/proto/eventlog"
	invocationpb "github.com/buildbuddy-io/buildbuddy/proto/invocation"
	invocationstatuspb "github.com/buildbuddy-io/buildbuddy/proto/invocation_status"
	targetpb "github.com/buildbuddy-io/buildbuddy/proto/target"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	grpcstatus "google.golang.org/grpc/status"
)

type invocationWatchTestRPC struct {
	bbspb.BuildBuddyServiceClient
	getInvocation    func(context.Context, *invocationpb.GetInvocationRequest) (*invocationpb.GetInvocationResponse, error)
	getEventLogChunk func(context.Context, *eventlogpb.GetEventLogChunkRequest) (*eventlogpb.GetEventLogChunkResponse, error)
	getTarget        func(context.Context, *targetpb.GetTargetRequest) (*targetpb.GetTargetResponse, error)
}

func (r *invocationWatchTestRPC) GetInvocation(ctx context.Context, req *invocationpb.GetInvocationRequest, _ ...grpc.CallOption) (*invocationpb.GetInvocationResponse, error) {
	return r.getInvocation(ctx, req)
}

func (r *invocationWatchTestRPC) GetEventLogChunk(ctx context.Context, req *eventlogpb.GetEventLogChunkRequest, _ ...grpc.CallOption) (*eventlogpb.GetEventLogChunkResponse, error) {
	return r.getEventLogChunk(ctx, req)
}

func (r *invocationWatchTestRPC) GetTarget(ctx context.Context, req *targetpb.GetTargetRequest, _ ...grpc.CallOption) (*targetpb.GetTargetResponse, error) {
	return r.getTarget(ctx, req)
}

type invocationWatchTestChunk struct {
	id          string
	nextChunkID string
	buffer      string
}

func invocationWatchTestResponse(status invocationstatuspb.InvocationStatus, success bool, firstChunkID string, chunked bool) *invocationpb.GetInvocationResponse {
	return &invocationpb.GetInvocationResponse{
		Invocation: []*invocationpb.Invocation{{
			Acl:                 &aclpb.ACL{GroupId: "test-group"},
			InvocationStatus:    status,
			Success:             success,
			HasChunkedEventLogs: chunked,
			LastChunkId:         firstChunkID,
		}},
	}
}

func invocationWatchTestTargetResponse(failedTest string) *targetpb.GetTargetResponse {
	if failedTest == "" {
		return &targetpb.GetTargetResponse{}
	}
	return &targetpb.GetTargetResponse{
		TargetGroups: []*targetpb.TargetGroup{{
			Targets: []*targetpb.Target{{
				Metadata: &targetpb.TargetMetadata{Label: failedTest},
			}},
		}},
	}
}

func newChunkedInvocationWatchTestClient(
	t *testing.T,
	invocationStatus invocationstatuspb.InvocationStatus,
	success bool,
	failedTest string,
	chunks []invocationWatchTestChunk,
	chunkError error,
) *client {
	t.Helper()

	chunkByID := make(map[string]invocationWatchTestChunk, len(chunks))
	for _, chunk := range chunks {
		chunkByID[chunk.id] = chunk
	}
	firstChunkID := "chunk-1"
	if len(chunks) > 0 {
		firstChunkID = chunks[0].id
	}
	rpc := &invocationWatchTestRPC{
		getInvocation: func(context.Context, *invocationpb.GetInvocationRequest) (*invocationpb.GetInvocationResponse, error) {
			return invocationWatchTestResponse(invocationStatus, success, firstChunkID, true), nil
		},
		getEventLogChunk: func(_ context.Context, request *eventlogpb.GetEventLogChunkRequest) (*eventlogpb.GetEventLogChunkResponse, error) {
			if chunkError != nil {
				return nil, chunkError
			}
			chunk, ok := chunkByID[request.GetChunkId()]
			if !ok {
				t.Errorf("unexpected chunk ID %q", request.GetChunkId())
				return nil, grpcstatus.Error(codes.NotFound, "unexpected chunk ID")
			}
			return &eventlogpb.GetEventLogChunkResponse{Buffer: []byte(chunk.buffer), NextChunkId: chunk.nextChunkID}, nil
		},
		getTarget: func(context.Context, *targetpb.GetTargetRequest) (*targetpb.GetTargetResponse, error) {
			return invocationWatchTestTargetResponse(failedTest), nil
		},
	}
	return &client{baseURL: "https://app.buildbuddy.io", rpc: rpc}
}

func newInvocationWatchTestClient(
	t *testing.T,
	invocationStatus invocationstatuspb.InvocationStatus,
	success bool,
	failedTest string,
) (*client, func() (int, int, *targetpb.GetTargetRequest)) {
	t.Helper()

	invocationCalls := 0
	targetCalls := 0
	var targetRequest *targetpb.GetTargetRequest
	var mu sync.Mutex
	rpc := &invocationWatchTestRPC{
		getInvocation: func(context.Context, *invocationpb.GetInvocationRequest) (*invocationpb.GetInvocationResponse, error) {
			mu.Lock()
			invocationCalls++
			mu.Unlock()
			return invocationWatchTestResponse(invocationStatus, success, "", false), nil
		},
		getTarget: func(_ context.Context, request *targetpb.GetTargetRequest) (*targetpb.GetTargetResponse, error) {
			mu.Lock()
			targetCalls++
			targetRequest = request
			mu.Unlock()
			return invocationWatchTestTargetResponse(failedTest), nil
		},
	}
	return &client{baseURL: "https://app.buildbuddy.io", rpc: rpc}, func() (int, int, *targetpb.GetTargetRequest) {
		mu.Lock()
		defer mu.Unlock()
		return invocationCalls, targetCalls, targetRequest
	}
}

const watchTestID = "invocation-test"

// Observed from GetEventLogChunk on BuildBuddy cloud, 2026-12-17 (invocation
// 2d4e66ab-4188-4dcd-9f8b-eddb9232c4de), for chunk ID "ffff" after chunks were written.
const observedIndexLimitMessage = "Log index limit exceeded."

func runInvocationWatch(t *testing.T, c *client, failFast bool) (invocationWatchResult, string, error) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "result.json")
	// A failed lookup must replace the previous run's success before callers read the file.
	if err := recordInvocationWatchOutcome(path, c, "previous", "success", "completed", true, ""); err != nil {
		t.Fatal(err)
	}
	var logs bytes.Buffer
	ticker := time.NewTicker(time.Millisecond)
	defer ticker.Stop()
	watchErr := watchInvocation(c, watchTestID, &logs, ticker.C, failFast, path)
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read result file: %v", err)
	}
	var result invocationWatchResult
	if err := json.Unmarshal(data, &result); err != nil {
		t.Fatalf("decode result file: %v\n%s", err, data)
	}
	if result.Version != 1 || result.InvocationID != watchTestID || result.URL != c.baseURL+"/invocation/"+watchTestID {
		t.Errorf("result identity fields = %+v", result)
	}
	return result, logs.String(), watchErr
}

func TestFailedTestFindsTimedOutTarget(t *testing.T) {
	const want = "//pkg:timed_out_test"
	c := &client{rpc: &invocationWatchTestRPC{
		getTarget: func(_ context.Context, request *targetpb.GetTargetRequest) (*targetpb.GetTargetResponse, error) {
			if request.GetStatus() == commonpb.Status_TIMED_OUT {
				return invocationWatchTestTargetResponse(want), nil
			}
			return invocationWatchTestTargetResponse(""), nil
		},
	}}

	label, err := failedTest(c, "invocation-test", "test-group")
	if err != nil {
		t.Fatal(err)
	}
	if label != want {
		t.Errorf("failedTest label = %q, want %q", label, want)
	}
}

func TestWatchInvocationWritesEarlyTestFailureResult(t *testing.T) {
	const failedTest = "//pkg:failed_test"
	client, requestCounts := newInvocationWatchTestClient(t, invocationstatuspb.InvocationStatus_PARTIAL_INVOCATION_STATUS, false, failedTest)
	result, _, err := runInvocationWatch(t, client, true)
	if err == nil || err.Error() != "first non-passing test result: //pkg:failed_test" {
		t.Fatalf("watchInvocation error = %v, want first failed target", err)
	}
	if result.State != "failure" || result.Reason != "test_failure" || result.InvocationComplete || result.FailedTest != failedTest {
		t.Errorf("early failure result = %+v", result)
	}
	invocations, targets, request := requestCounts()
	if invocations != 2 || targets != 1 {
		t.Errorf("API call counts = GetInvocation %d, GetTarget %d; want 2 and 1", invocations, targets)
	}
	if request.GetInvocationId() != watchTestID || request.GetRequestContext().GetGroupId() != "test-group" || request.GetStatus().String() != "FAILED" {
		t.Errorf("GetTarget request = %+v", request)
	}
}

type watchCase struct {
	name         string
	status       invocationstatuspb.InvocationStatus
	success      bool
	wantState    string
	wantReason   string
	wantComplete bool
	wantError    bool
}

func terminalWatchCases() []watchCase {
	return []watchCase{
		{
			name:         "success",
			status:       invocationstatuspb.InvocationStatus_COMPLETE_INVOCATION_STATUS,
			success:      true,
			wantState:    "success",
			wantReason:   "completed",
			wantComplete: true,
		},
		{
			name:         "failure",
			status:       invocationstatuspb.InvocationStatus_COMPLETE_INVOCATION_STATUS,
			wantState:    "failure",
			wantReason:   "completed",
			wantComplete: true,
		},
		{
			name:       "disconnected",
			status:     invocationstatuspb.InvocationStatus_DISCONNECTED_INVOCATION_STATUS,
			wantState:  "error",
			wantReason: "disconnected",
			wantError:  true,
		},
	}
}

func (test watchCase) checkResult(t *testing.T, result invocationWatchResult) {
	t.Helper()
	if result.State != test.wantState || result.Reason != test.wantReason || result.InvocationComplete != test.wantComplete {
		t.Errorf("result = %+v, want state %q, reason %q, complete %t", result, test.wantState, test.wantReason, test.wantComplete)
	}
}

func TestWatchInvocationWritesTerminalResult(t *testing.T) {
	for _, test := range terminalWatchCases() {
		t.Run(test.name, func(t *testing.T) {
			client, _ := newInvocationWatchTestClient(t, test.status, test.success, "")
			result, _, err := runInvocationWatch(t, client, false)
			if (err != nil) != test.wantError {
				t.Fatalf("watchInvocation error = %v, wantError %v", err, test.wantError)
			}
			test.checkResult(t, result)
		})
	}
}

func TestWatchInvocationResultWhenProtocolLogReadFails(t *testing.T) {
	tests := append(terminalWatchCases(), watchCase{
		name:       "still-running",
		status:     invocationstatuspb.InvocationStatus_PARTIAL_INVOCATION_STATUS,
		wantState:  "pending",
		wantReason: "watching",
	})
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			client := newChunkedInvocationWatchTestClient(
				t,
				test.status,
				test.success,
				"",
				nil,
				grpcstatus.Error(codes.PermissionDenied, "event-log access denied"),
			)
			result, _, err := runInvocationWatch(t, client, false)
			if err == nil || grpcstatus.Code(err) != codes.PermissionDenied || !strings.Contains(err.Error(), "event-log access denied") {
				t.Fatalf("watchInvocation error = %v, want event-log permission failure", err)
			}
			test.checkResult(t, result)
		})
	}
}

func TestWatchInvocationPreservesInitialTerminalOutcomeWhenRefreshFails(t *testing.T) {
	invocationCalls := 0
	rpc := &invocationWatchTestRPC{
		getInvocation: func(context.Context, *invocationpb.GetInvocationRequest) (*invocationpb.GetInvocationResponse, error) {
			invocationCalls++
			if invocationCalls > 1 {
				return nil, grpcstatus.Error(codes.Unavailable, "BuildBuddy unavailable")
			}
			return invocationWatchTestResponse(invocationstatuspb.InvocationStatus_COMPLETE_INVOCATION_STATUS, true, "", false), nil
		},
	}
	client := &client{baseURL: "https://app.buildbuddy.io", rpc: rpc}
	result, _, err := runInvocationWatch(t, client, false)
	if err == nil || grpcstatus.Code(err) != codes.Unavailable || !strings.Contains(err.Error(), "BuildBuddy unavailable") {
		t.Fatalf("watchInvocation error = %v, want refresh failure", err)
	}
	if result.State != "success" || result.Reason != "completed" || !result.InvocationComplete {
		t.Errorf("result after refresh failure = %+v", result)
	}
}

func TestWatchInvocationStreamsTerminalChunks(t *testing.T) {
	client := newChunkedInvocationWatchTestClient(
		t,
		invocationstatuspb.InvocationStatus_COMPLETE_INVOCATION_STATUS,
		true,
		"",
		[]invocationWatchTestChunk{
			{id: "chunk-1", nextChunkID: "chunk-2", buffer: "first chunk\n"},
			{id: "chunk-2", buffer: "second chunk\n"},
		},
		nil,
	)
	result, logs, err := runInvocationWatch(t, client, false)
	if err != nil {
		t.Fatalf("watchInvocation error = %v", err)
	}
	if !strings.HasSuffix(logs, "first chunk\nsecond chunk\n") {
		t.Errorf("streamed logs = %q", logs)
	}
	if result.State != "success" || result.Reason != "completed" || !result.InvocationComplete {
		t.Errorf("terminal result = %+v", result)
	}
}

func TestWatchInvocationRecoversFromUnreadableTailAndStreamsHistoryAndLiveCursor(t *testing.T) {
	invocationCalls := 0
	chunkIDs := make([]string, 0, 5)
	liveChunkCalls := 0
	rpc := &invocationWatchTestRPC{
		getInvocation: func(context.Context, *invocationpb.GetInvocationRequest) (*invocationpb.GetInvocationResponse, error) {
			invocationCalls++
			status := invocationstatuspb.InvocationStatus_PARTIAL_INVOCATION_STATUS
			success := false
			if invocationCalls >= 6 {
				status = invocationstatuspb.InvocationStatus_COMPLETE_INVOCATION_STATUS
				success = true
			}
			return invocationWatchTestResponse(status, success, "ffff", true), nil
		},
		getEventLogChunk: func(_ context.Context, request *eventlogpb.GetEventLogChunkRequest) (*eventlogpb.GetEventLogChunkResponse, error) {
			chunkID := request.GetChunkId()
			chunkIDs = append(chunkIDs, chunkID)
			switch chunkID {
			case "ffff":
				return nil, grpcstatus.Error(codes.ResourceExhausted, observedIndexLimitMessage)
			case "0000":
				return &eventlogpb.GetEventLogChunkResponse{Buffer: []byte("history\n"), NextChunkId: "0001"}, nil
			case "0001":
				liveChunkCalls++
				if liveChunkCalls == 1 {
					return &eventlogpb.GetEventLogChunkResponse{Buffer: []byte("live"), NextChunkId: "0001", Live: true}, nil
				}
				return &eventlogpb.GetEventLogChunkResponse{Buffer: []byte("live tail\n"), NextChunkId: "0002"}, nil
			case "0002":
				return &eventlogpb.GetEventLogChunkResponse{Buffer: []byte("done\n")}, nil
			default:
				t.Errorf("unexpected chunk ID %q", chunkID)
				return nil, grpcstatus.Error(codes.NotFound, "unexpected chunk ID")
			}
		},
		getTarget: func(context.Context, *targetpb.GetTargetRequest) (*targetpb.GetTargetResponse, error) {
			return &targetpb.GetTargetResponse{}, nil
		},
	}
	client := &client{baseURL: "https://app.buildbuddy.io", rpc: rpc}
	result, logs, err := runInvocationWatch(t, client, false)
	if err != nil {
		t.Fatalf("watchInvocation error = %v", err)
	}
	if got, want := chunkIDs, []string{"ffff", "0000", "0001", "0001", "0002"}; !reflect.DeepEqual(got, want) {
		t.Errorf("requested chunk IDs = %v, want %v", got, want)
	}
	if got, want := logs, "Watching BuildBuddy invocation invocation-test (https://app.buildbuddy.io/invocation/invocation-test)\nhistory\nlive tail\ndone\n"; got != want {
		t.Errorf("streamed logs = %q, want %q", got, want)
	}
	if result.State != "success" || result.Reason != "completed" || !result.InvocationComplete {
		t.Errorf("terminal result = %+v", result)
	}
}

func TestWatchInvocationContinuesStatusAfterPersistentLogIndexLimit(t *testing.T) {
	invocationCalls := 0
	chunkIDs := make([]string, 0, 2)
	rpc := &invocationWatchTestRPC{
		getInvocation: func(context.Context, *invocationpb.GetInvocationRequest) (*invocationpb.GetInvocationResponse, error) {
			invocationCalls++
			status := invocationstatuspb.InvocationStatus_PARTIAL_INVOCATION_STATUS
			success := false
			if invocationCalls >= 4 {
				status = invocationstatuspb.InvocationStatus_COMPLETE_INVOCATION_STATUS
				success = true
			}
			return invocationWatchTestResponse(status, success, "ffff", true), nil
		},
		getEventLogChunk: func(_ context.Context, request *eventlogpb.GetEventLogChunkRequest) (*eventlogpb.GetEventLogChunkResponse, error) {
			chunkIDs = append(chunkIDs, request.GetChunkId())
			return nil, grpcstatus.Error(codes.ResourceExhausted, observedIndexLimitMessage)
		},
		getTarget: func(context.Context, *targetpb.GetTargetRequest) (*targetpb.GetTargetResponse, error) {
			return &targetpb.GetTargetResponse{}, nil
		},
	}
	client := &client{baseURL: "https://app.buildbuddy.io", rpc: rpc}
	result, _, err := runInvocationWatch(t, client, false)
	if err == nil || grpcstatus.Code(err) != codes.ResourceExhausted || !strings.Contains(err.Error(), "Log index limit exceeded") {
		t.Fatalf("watchInvocation error = %v, want the deferred event-log failure", err)
	}
	if got, want := chunkIDs, []string{"ffff", "0000"}; !reflect.DeepEqual(got, want) {
		t.Errorf("requested chunk IDs = %v, want one fallback attempt: %v", got, want)
	}
	if invocationCalls != 4 {
		t.Errorf("GetInvocation calls = %d, want 4 including terminal observation", invocationCalls)
	}
	if result.State != "success" || result.Reason != "completed" || !result.InvocationComplete {
		t.Errorf("terminal result after log failure = %+v", result)
	}
}

func TestWatchInvocationFailFastTargetOverridesObservedCompletion(t *testing.T) {
	for name, nextChunkID := range map[string]string{"final log chunk": "", "more log chunks": "chunk-2"} {
		t.Run(name, func(t *testing.T) {
			const failedTest = "//pkg:failed_test"
			client := newChunkedInvocationWatchTestClient(
				t,
				invocationstatuspb.InvocationStatus_COMPLETE_INVOCATION_STATUS,
				false,
				failedTest,
				// Leave chunk-2 unserved so fetching it before reporting failure fails the test.
				[]invocationWatchTestChunk{{id: "chunk-1", nextChunkID: nextChunkID, buffer: "first chunk\n"}},
				nil,
			)
			result, _, err := runInvocationWatch(t, client, true)
			if err == nil || !strings.Contains(err.Error(), failedTest) {
				t.Fatalf("watchInvocation error = %v, want failing target", err)
			}
			if result.State != "failure" || result.Reason != "test_failure" || !result.InvocationComplete || result.FailedTest != failedTest {
				t.Errorf("fail-fast result = %+v", result)
			}
		})
	}
}

func TestWatchInvocationLeavesPendingResultWhenLookupFails(t *testing.T) {
	rpc := &invocationWatchTestRPC{
		getInvocation: func(context.Context, *invocationpb.GetInvocationRequest) (*invocationpb.GetInvocationResponse, error) {
			return nil, grpcstatus.Error(codes.Unavailable, "BuildBuddy unavailable")
		},
	}
	client := &client{baseURL: "https://app.buildbuddy.io", rpc: rpc}
	result, _, err := runInvocationWatch(t, client, true)
	if err == nil {
		t.Fatal("watchInvocation succeeded after GetInvocation failed")
	}
	if result.State != "pending" || result.Reason != "watching" || result.InvocationComplete {
		t.Errorf("result after failed lookup = %+v", result)
	}
}

// Live chunk responses follow BuildBuddy cloud as traced on 2026-12-17 (invocation
// b3e93126-6347-4378-887f-4de5dd23856e): a live chunk names itself as next, and
// Bazel's progress lines are rewritten in place between reads.
func liveWatchTestRPC(t *testing.T, buffers []string, tick chan<- time.Time, chunkReads *int) *invocationWatchTestRPC {
	t.Helper()
	invocationCalls := 0
	return &invocationWatchTestRPC{
		getInvocation: func(context.Context, *invocationpb.GetInvocationRequest) (*invocationpb.GetInvocationResponse, error) {
			invocationCalls++
			status := invocationstatuspb.InvocationStatus_PARTIAL_INVOCATION_STATUS
			if invocationCalls > len(buffers) {
				status = invocationstatuspb.InvocationStatus_COMPLETE_INVOCATION_STATUS
			}
			return invocationWatchTestResponse(status, true, "0000", true), nil
		},
		getEventLogChunk: func(_ context.Context, request *eventlogpb.GetEventLogChunkRequest) (*eventlogpb.GetEventLogChunkResponse, error) {
			if request.GetChunkId() != "0000" {
				t.Errorf("unexpected chunk ID %q", request.GetChunkId())
			}
			index := min(*chunkReads, len(buffers)-1)
			*chunkReads++
			if *chunkReads == len(buffers) {
				return &eventlogpb.GetEventLogChunkResponse{Buffer: []byte(buffers[index])}, nil
			}
			// Release exactly one tick per live read; a read that does not wait for it
			// finds the next tick missing and the test deadlocks instead of passing.
			tick <- time.Time{}
			return &eventlogpb.GetEventLogChunkResponse{Buffer: []byte(buffers[index]), NextChunkId: "0000", Live: true}, nil
		},
		getTarget: func(context.Context, *targetpb.GetTargetRequest) (*targetpb.GetTargetResponse, error) {
			return &targetpb.GetTargetResponse{}, nil
		},
	}
}

func TestWatchInvocationPrintsRewrittenLiveLinesOnce(t *testing.T) {
	buffers := []string{
		"INFO: Invocation ID: x\n[1 / 3] building\npartial",
		"INFO: Invocation ID: x\n[2 / 3] building\n",
		"INFO: Invocation ID: x\n[2 / 3] building\nINFO: Build completed successfully\n",
	}
	tick := make(chan time.Time, 1)
	chunkReads := 0
	client := &client{baseURL: "https://app.buildbuddy.io", rpc: liveWatchTestRPC(t, buffers, tick, &chunkReads)}
	var logs bytes.Buffer
	if err := watchInvocation(client, watchTestID, &logs, tick, false, ""); err != nil {
		t.Fatalf("watchInvocation error = %v", err)
	}
	want := "Watching BuildBuddy invocation invocation-test (https://app.buildbuddy.io/invocation/invocation-test)\n" +
		"INFO: Invocation ID: x\n[1 / 3] building\n[2 / 3] building\nINFO: Build completed successfully\n"
	if got := logs.String(); got != want {
		t.Errorf("streamed logs = %q, want %q", got, want)
	}
	if chunkReads != len(buffers) {
		t.Errorf("chunk reads = %d, want one per tick: %d", chunkReads, len(buffers))
	}
}

func TestNewLogBytesResumesAtTheChangedLine(t *testing.T) {
	for _, test := range []struct {
		name, written, buffer string
		live                  bool
		out, consumed         string
	}{
		{"appended line", "a\n", "a\nb\n", true, "b\n", "a\nb\n"},
		{"live partial line held back", "a\n", "a\nb", true, "", "a\n"},
		{"final partial line written", "a\n", "a\nb", false, "b", "a\nb"},
		{"rewritten line reprinted whole", "a\n[1 / 3]\n", "a\n[2 / 3]\n", true, "[2 / 3]\n", "a\n[2 / 3]\n"},
		{"shrunk screen writes nothing", "a\nb\n", "a\n", true, "", "a\n"},
		{"new chunk", "", "c\n", false, "c\n", "c\n"},
	} {
		t.Run(test.name, func(t *testing.T) {
			out, consumed := newLogBytes([]byte(test.written), []byte(test.buffer), test.live)
			if string(out) != test.out || string(consumed) != test.consumed {
				t.Errorf("newLogBytes = (%q, %q), want (%q, %q)", out, consumed, test.out, test.consumed)
			}
		})
	}
}
