package runtimecontrol

import (
	"context"
	"time"

	environmentruntimepb "github.com/agentydragon/ducktape/agentplane/env/runtime/control/environmentruntimepb"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	sandboxapi "github.com/agentydragon/ducktape/agentplane/sandboxes/api"
	"github.com/agentydragon/ducktape/agentplane/sandboxes/environmentruntimeclient"
	"google.golang.org/protobuf/types/known/timestamppb"
)

// GatewaySuspender fences Runtime admission through the Runner Gateway. Generations survive
// controller restarts and distinguish delayed calls from a later attempt.
type GatewaySuspender struct {
	TLS    *peertls.ClientTLS
	Target string
}

func (g GatewaySuspender) withClient(ctx context.Context, sandbox *sandboxapi.Sandbox, call func(context.Context, environmentruntimepb.EnvironmentRuntimeClient) error) error {
	return environmentruntimeclient.WithClient(ctx, environmentruntimeclient.Config{
		Target: environmentruntimeclient.ExpandTarget(g.Target, sandbox.Namespace),
		TLS:    g.TLS, Timeout: quiesceTimeout, EnvironmentUID: string(sandbox.UID),
	}, call)
}

func (g GatewaySuspender) Prepare(ctx context.Context, sandbox *sandboxapi.Sandbox, generation int64, idleSince time.Time) error {
	return g.withClient(ctx, sandbox, func(ctx context.Context, client environmentruntimepb.EnvironmentRuntimeClient) error {
		_, err := client.PrepareSuspend(ctx, &environmentruntimepb.PrepareSuspendRequest{
			Generation: generation, IfIdleSince: timestamppb.New(idleSince),
		})
		return err
	})
}

func (g GatewaySuspender) Resume(ctx context.Context, sandbox *sandboxapi.Sandbox, generation int64) error {
	return g.withClient(ctx, sandbox, func(ctx context.Context, client environmentruntimepb.EnvironmentRuntimeClient) error {
		_, err := client.ResumeAdmission(ctx, &environmentruntimepb.ResumeAdmissionRequest{Generation: generation})
		return err
	})
}

func (g *LifecycleGateway) Prepare(ctx context.Context, sb *sandboxapi.Sandbox, generation int64, idle time.Time) error {
	if _, err := drainingAssignment(sb); err != nil {
		return err
	}
	req := g.fence(sb, environmentruntimepb.LifecycleFence_PREPARE)
	req.SuspensionGeneration = generation
	req.IfIdleSince = timestamppb.New(idle)
	ctx, cancel := context.WithTimeout(ctx, quiesceTimeout)
	defer cancel()
	_, err := g.client.PrepareSuspend(ctx, req)
	return err
}

func (g *LifecycleGateway) Resume(ctx context.Context, sb *sandboxapi.Sandbox, generation int64) error {
	if _, err := drainingAssignment(sb); err != nil {
		return err
	}
	req := g.fence(sb, environmentruntimepb.LifecycleFence_RESUME)
	req.SuspensionGeneration = generation
	ctx, cancel := context.WithTimeout(ctx, quiesceTimeout)
	defer cancel()
	_, err := g.client.ResumeAdmission(ctx, req)
	return err
}
