package runtimecontrol

import (
	"context"
	"time"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/sandboxapi"
	environmentruntimepb "github.com/agentydragon/ducktape/agentplane/env/runtime/control/environmentruntimepb"
	"google.golang.org/protobuf/types/known/timestamppb"
)

func (g *LifecycleGateway) Prepare(ctx context.Context, sb *sandboxapi.Sandbox, generation int64, idle time.Time) error {
	if _, err := drainingAssignment(sb); err != nil {
		return err
	}
	req := g.fence(sb, environmentruntimepb.LifecycleFence_OPERATION_PREPARE)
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
	req := g.fence(sb, environmentruntimepb.LifecycleFence_OPERATION_RESUME)
	req.SuspensionGeneration = generation
	ctx, cancel := context.WithTimeout(ctx, quiesceTimeout)
	defer cancel()
	_, err := g.client.ResumeAdmission(ctx, req)
	return err
}
