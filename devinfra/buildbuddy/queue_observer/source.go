package main

import (
	"context"
	"fmt"
	"slices"
	"time"

	bb "github.com/buildbuddy-io/buildbuddy/proto/buildbuddy_service"
	espb "github.com/buildbuddy-io/buildbuddy/proto/execution_stats"
	inv "github.com/buildbuddy-io/buildbuddy/proto/invocation"
	isp "github.com/buildbuddy-io/buildbuddy/proto/invocation_status"
	repb "github.com/buildbuddy-io/buildbuddy/proto/remote_execution"
	sf "github.com/buildbuddy-io/buildbuddy/proto/stat_filter"
	"golang.org/x/sync/errgroup"
	"google.golang.org/protobuf/types/known/timestamppb"
)

const (
	pool          = "kvm-vm"
	repo          = "https://github.com/agentydragon/ducktape"
	historyWindow = 2 * time.Hour
)

var targets = map[string]string{
	"//agentplane/system_tests/suites:test_firecracker": "firecracker",
	"//agentplane/system_tests/suites:test_vm":          "kubevirt",
}

type source struct {
	client     bb.BuildBuddyServiceClient
	active     []string
	discovered time.Time
}

// SearchExecution is an index of historical work. Only invocation lookups
// exposed the live TestRunner IDs in the hosted API.
func (s *source) discover(ctx context.Context, now time.Time) error {
	req := &inv.SearchInvocationRequest{Count: 100, Query: &inv.InvocationQuery{
		RepoUrl: repo, Command: "test", UpdatedAfter: timestamppb.New(now.Add(-24 * time.Hour)),
		Status: []isp.OverallStatus{isp.OverallStatus_IN_PROGRESS},
	}}
	var ids []string
	for {
		page, err := s.client.SearchInvocation(ctx, req)
		if err != nil {
			return fmt.Errorf("discover invocations: %w", err)
		}
		for _, v := range page.GetInvocation() {
			if v.GetInvocationId() == "" {
				return fmt.Errorf("missing invocation ID")
			}
			ids = append(ids, v.GetInvocationId())
		}
		// Bound RPC fanout even if a stale page repeats indefinitely.
		if len(ids) > 100 {
			return fmt.Errorf("over 100 active invocations")
		}
		if page.GetNextPageToken() == "" {
			break
		}
		if len(page.GetInvocation()) == 0 || req.PageToken == page.GetNextPageToken() {
			return fmt.Errorf("non-advancing invocation page")
		}
		req.PageToken = page.GetNextPageToken()
	}
	slices.Sort(ids)
	s.active = slices.Compact(ids)
	s.discovered = now
	return nil
}

func (s *source) live(ctx context.Context, now time.Time) (map[string]observation, error) {
	if now.Sub(s.discovered) >= 30*time.Second {
		if err := s.discover(ctx, now); err != nil {
			return nil, err
		}
	}
	// A large invocation can have thousands of unrelated actions. Filter at
	// the service and recheck each result since some backends ignore the filter.
	g, ctx := errgroup.WithContext(ctx)
	g.SetLimit(4)
	pages := make([][]*espb.Execution, len(s.active)*len(targets))
	next := 0
	for _, id := range s.active {
		for label := range targets {
			index := next
			next++
			g.Go(func() error {
				req := &espb.GetExecutionRequest{ExecutionLookup: &espb.ExecutionLookup{InvocationId: id, TargetLabel: label}}
				r, err := s.client.GetExecution(ctx, req)
				if err != nil {
					return fmt.Errorf("read executions: %w", err)
				}
				pages[index] = r.GetExecution()
				return nil
			})
		}
	}
	if err := g.Wait(); err != nil {
		return nil, err
	}
	rows := make(map[string]observation)
	for _, page := range pages {
		for _, e := range page {
			suite := targets[e.GetTargetLabel()]
			if suite == "" || e.GetActionMnemonic() != "TestRunner" {
				continue
			}
			id := e.GetExecutionId()
			if id == "" {
				return nil, fmt.Errorf("missing execution ID")
			}
			current := observation{suite: suite, state: classify(e)}
			if old, ok := rows[id]; ok {
				if old.suite != suite {
					return nil, fmt.Errorf("conflicting execution targets")
				}
				// Aliases can straddle a stage transition. Prefer terminal over
				// executing, and executing over an older pre-execution observation.
				current.state = max(current.state, old.state)
			}
			rows[id] = current
		}
	}
	return rows, nil
}

// Reconcile against a separate, overlapping, pool-scoped search so a
// completely missed invocation can still contribute to the denominator.
func (s *source) history(ctx context.Context, now time.Time) ([]*espb.Execution, error) {
	req := &espb.SearchExecutionRequest{Count: 500, Query: &espb.ExecutionQuery{
		UpdatedAfter: timestamppb.New(now.Add(-historyWindow)), UpdatedBefore: timestamppb.New(now),
		DimensionFilter: []*sf.DimensionFilter{{Dimension: &sf.Dimension{Execution: sf.ExecutionDimensionType_EFFECTIVE_POOL_EXECUTION_DIMENSION.Enum()}, Value: pool}},
	}}
	var rows []*espb.Execution
	for page := 0; page < 10; page++ {
		r, err := s.client.SearchExecution(ctx, req)
		if err != nil {
			return nil, fmt.Errorf("read history: %w", err)
		}
		for _, link := range r.GetExecution() {
			e := link.GetExecution()
			if e.GetStage() == repb.ExecutionStage_COMPLETED && targets[e.GetTargetLabel()] != "" && e.GetActionMnemonic() == "TestRunner" && e.GetExecutionId() != "" {
				rows = append(rows, e)
			}
		}
		if r.GetNextPageToken() == "" {
			return rows, nil
		}
		req.PageToken = r.GetNextPageToken()
	}
	return nil, fmt.Errorf("too many history pages")
}
