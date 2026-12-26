package main

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	bb "github.com/buildbuddy-io/buildbuddy/proto/buildbuddy_service"
	espb "github.com/buildbuddy-io/buildbuddy/proto/execution_stats"
	inv "github.com/buildbuddy-io/buildbuddy/proto/invocation"
	repb "github.com/buildbuddy-io/buildbuddy/proto/remote_execution"
	"github.com/prometheus/client_golang/prometheus"
	"google.golang.org/grpc"
	"google.golang.org/protobuf/types/known/timestamppb"
)

const vmLabel = "//agentplane/system_tests/suites:test_vm"

type fakeBB struct {
	bb.BuildBuddyServiceClient
	fail bool
	loop bool
}

func (f *fakeBB) SearchInvocation(_ context.Context, req *inv.SearchInvocationRequest, _ ...grpc.CallOption) (*inv.SearchInvocationResponse, error) {
	q := req.GetQuery()
	if q.GetRepoUrl() != repo || q.GetCommand() != "test" || len(q.GetRole()) != 0 || len(q.GetStatus()) != 1 || q.GetStatus()[0].String() != "IN_PROGRESS" {
		return nil, errors.New("wrong invocation scope")
	}
	if req.GetPageToken() == "" || f.loop {
		return &inv.SearchInvocationResponse{Invocation: []*inv.Invocation{{InvocationId: "first"}}, NextPageToken: "next"}, nil
	}
	return &inv.SearchInvocationResponse{Invocation: []*inv.Invocation{{InvocationId: "second"}, {InvocationId: "first"}}}, nil
}

func (f *fakeBB) GetExecution(_ context.Context, req *espb.GetExecutionRequest, _ ...grpc.CallOption) (*espb.GetExecutionResponse, error) {
	l := req.GetExecutionLookup()
	if targets[l.GetTargetLabel()] == "" || req.GetInlineExecuteResponse() {
		return nil, errors.New("wrong execution scope")
	}
	if l.GetTargetLabel() != vmLabel {
		return &espb.GetExecutionResponse{}, nil
	}
	stage := repb.ExecutionStage_UNKNOWN
	if l.GetInvocationId() == "second" {
		if f.fail {
			return nil, errors.New("unavailable")
		}
		stage = repb.ExecutionStage_EXECUTING
	}
	return &espb.GetExecutionResponse{Execution: []*espb.Execution{
		{ExecutionId: "shared", TargetLabel: vmLabel, ActionMnemonic: "TestRunner", Stage: stage},
		{ExecutionId: "waiting", TargetLabel: vmLabel, ActionMnemonic: "TestRunner"},
		{ExecutionId: "compile", TargetLabel: vmLabel, ActionMnemonic: "GoCompilePkg"},
		{ExecutionId: "other", TargetLabel: "//unrelated", ActionMnemonic: "TestRunner"},
	}}, nil
}

func TestLiveAliasesAndPartialFailure(t *testing.T) {
	api := &fakeBB{}
	s := source{client: api}
	now := time.Now()
	rows, err := s.live(t.Context(), now)
	if err != nil || len(s.active) != 2 || len(rows) != 2 || rows["shared"].state != running || rows["waiting"].state != pending {
		t.Fatalf("rows=%v active=%v err=%v", rows, s.active, err)
	}
	api.fail = true
	if rows, err = s.live(t.Context(), now.Add(15*time.Second)); err == nil || rows != nil {
		t.Fatal("accepted partial result")
	}
	api.loop = true
	if err := s.discover(t.Context(), now.Add(time.Minute)); err == nil {
		t.Fatal("accepted stuck pagination")
	}
}

func TestStages(t *testing.T) {
	for _, c := range []struct {
		stage  repb.ExecutionStage_Value
		worker int64
		want   state
	}{
		{repb.ExecutionStage_UNKNOWN, 0, pending},
		{repb.ExecutionStage_QUEUED, 0, pending},
		{repb.ExecutionStage_CACHE_CHECK, 0, uncertain},
		{repb.ExecutionStage_UNKNOWN, 10, running},
		{repb.ExecutionStage_EXECUTING, 0, running},
		{repb.ExecutionStage_COMPLETED, 10, completed},
	} {
		e := &espb.Execution{Stage: c.stage, ExecutedActionMetadata: &repb.ExecutedActionMetadata{WorkerStartTimestamp: timestamppb.New(time.Unix(c.worker, 0))}}
		if got := classify(e); got != c.want {
			t.Errorf("classify(%v)=%v want %v", e, got, c.want)
		}
	}
}

func fixture(t *testing.T) (*observer, func(string, string, float64)) {
	reg := prometheus.NewRegistry()
	o := newObserver(prometheus.WrapRegistererWith(prometheus.Labels{"pool": pool}, reg), time.Unix(1000, 0))
	return o, func(name, selector string, want float64) {
		t.Helper()
		families, err := reg.Gather()
		if err != nil {
			t.Fatal(err)
		}
		for _, f := range families {
			if f.GetName() != "buildbuddy_observer_"+name {
				continue
			}
			for _, m := range f.GetMetric() {
				labels := map[string]string{}
				for _, l := range m.GetLabel() {
					labels[l.GetName()] = l.GetValue()
				}
				if labels["pool"] != pool {
					t.Fatalf("missing pool: %v", m)
				}
				if strings.Join([]string{labels["suite"], labels["outcome"] + labels["timing"]}, "/") != selector {
					continue
				}
				got := m.GetGauge().GetValue() + m.GetCounter().GetValue()
				if got != want {
					t.Errorf("%s{%s}=%v want %v", name, selector, got, want)
				}
				return
			}
		}
		t.Errorf("missing %s{%s}", name, selector)
	}
}

func TestScanLifecycle(t *testing.T) {
	o, check := fixture(t)
	rows := map[string]observation{"job": {"firecracker", pending}}
	o.commit(time.Unix(1000, 0), 2, rows, nil)
	o.commit(time.Unix(1015, 0), 1, rows, nil)
	check("oldest_pending_seconds", "firecracker/", 15)
	check("pending_executions", "kubevirt/", 0)
	check("active_invocations", "/", 1)
	o.commit(time.Unix(1030, 0), 0, nil, errors.New("partial"))
	check("scan_complete", "/", 0)
	check("last_success_timestamp_seconds", "/", 1015)
	check("pending_executions", "firecracker/", 1)
	o.commit(time.Unix(1045, 0), 0, nil, nil)
	check("scan_complete", "/", 1)
	check("uncertain_executions", "firecracker/", 1)
	check("pending_executions", "firecracker/", 0)
	o.commit(time.Unix(1100, 0), 0, nil, nil)
	check("uncertain_executions", "firecracker/", 0)
	rows["job"] = observation{"firecracker", running}
	o.commit(time.Unix(1115, 0), 1, rows, nil)
	check("running_executions", "firecracker/", 1)
	rows["job"] = observation{"firecracker", pending}
	o.commit(time.Unix(1118, 0), 1, rows, nil)
	o.commit(time.Unix(1120, 0), 1, rows, nil)
	check("uncertain_executions", "firecracker/", 1)
	check("pending_executions", "firecracker/", 0)
	rows["job"] = observation{"firecracker", completed}
	o.commit(time.Unix(1130, 0), 1, rows, nil)
	rows["job"] = observation{"firecracker", pending}
	o.commit(time.Unix(1145, 0), 1, rows, nil)
	check("pending_executions", "firecracker/", 0)
	check("running_executions", "firecracker/", 0)
	o.commit(time.Unix(1145, 0).Add(historyWindow), 0, nil, nil)
	if len(o.records) != 0 {
		t.Fatal("terminal record never expired")
	}
}

func finished(id string, queued, start int64) *espb.Execution {
	return &espb.Execution{
		ExecutionId: id, TargetLabel: vmLabel, ActionMnemonic: "TestRunner", Stage: repb.ExecutionStage_COMPLETED,
		ExecutedActionMetadata: &repb.ExecutedActionMetadata{QueuedTimestamp: timestamppb.New(time.Unix(queued, 0)), WorkerStartTimestamp: timestamppb.New(time.Unix(start, 0)), WorkerCompletedTimestamp: timestamppb.New(time.Unix(start+20, 0))},
	}
}

func (f *fakeBB) SearchExecution(_ context.Context, req *espb.SearchExecutionRequest, _ ...grpc.CallOption) (*espb.SearchExecutionResponse, error) {
	filters := req.GetQuery().GetDimensionFilter()
	if len(filters) != 1 || filters[0].GetDimension().GetExecution().String() != "EFFECTIVE_POOL_EXECUTION_DIMENSION" || filters[0].GetValue() != pool {
		return nil, errors.New("missing pool filter")
	}
	if req.PageToken == "" {
		return &espb.SearchExecutionResponse{NextPageToken: "later", Execution: []*espb.ExecutionWithInvocationMetadata{{Execution: finished("seen", 1005, 1080)}}}, nil
	}
	out := &espb.SearchExecutionResponse{}
	for _, e := range []*espb.Execution{finished("seen", 1005, 1080), finished("miss", 1010, 1070), finished("old", 100, 200), finished("short", 1020, 1021), finished("bad", 1040, 1030), finished("gap", 960, 1060)} {
		out.Execution = append(out.Execution, &espb.ExecutionWithInvocationMetadata{Execution: e})
	}
	return out, nil
}

func TestFirstPendingTiming(t *testing.T) {
	o, check := fixture(t)
	rows := map[string]observation{}
	for _, id := range []string{"early", "atQueue", "atStart", "late"} {
		rows[id] = observation{"kubevirt", pending}
	}
	o.commit(time.Unix(1015, 0), 1, rows, nil)
	o.commit(time.Unix(1030, 0), 1, rows, nil)
	completed := []*espb.Execution{
		finished("early", 1016, 1018), finished("atQueue", 1015, 1018),
		finished("atStart", 1005, 1015), finished("late", 1005, 1010), finished("unseen", 1005, 1007),
	}
	for range 2 {
		o.audit(time.Unix(1100, 0), completed)
	}
	check("first_pending_total", "kubevirt/before_queue", 1)
	check("first_pending_total", "kubevirt/in_wait", 1)
	check("first_pending_total", "kubevirt/after_start", 2)
	check("first_pending_total", "firecracker/after_start", 0)
	check("executions_total", "kubevirt/missed_pending", 0)
}

func TestIndependentAudit(t *testing.T) {
	o, check := fixture(t)
	s := source{client: &fakeBB{}}
	for sec := int64(1000); sec <= 1100; sec += 15 {
		rows := map[string]observation{}
		if sec == 1015 {
			rows["seen"] = observation{"kubevirt", pending}
		}
		o.commit(time.Unix(sec, 0), 0, rows, nil)
	}
	now := time.Unix(1200, 0)
	rows, err := s.history(t.Context(), now)
	if err != nil {
		t.Fatal(err)
	}
	o.audit(now, rows)
	o.audit(now, rows)
	for _, outcome := range []string{"seen_pending", "missed_pending", "unknown"} {
		check("executions_total", "kubevirt/"+outcome, 1)
	}
	check("first_pending_total", "kubevirt/in_wait", 1)
	check("last_history_success_timestamp_seconds", "/", 1200)
}
