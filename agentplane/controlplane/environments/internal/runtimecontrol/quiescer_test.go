package runtimecontrol

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/environmentapi"
	"github.com/agentydragon/ducktape/agentplane/env/api/environmentruntimepb"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	peertlstesting "github.com/agentydragon/ducktape/agentplane/net/peertls/testing"
	sessionpb "github.com/agentydragon/ducktape/agentplane/proto/session"
	"github.com/agentydragon/ducktape/agentplane/testing/grpcserver"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func TestQuiesceResultTreatsOnlyQuiescedAsFinal(t *testing.T) {
	stageResponse := func(stage sessionpb.QuiesceStage) *sessionpb.QuiesceResponse {
		return &sessionpb.QuiesceResponse{Stage: stage}
	}

	tests := []struct {
		name      string
		response  *sessionpb.QuiesceResponse
		quiescing bool
	}{
		{
			name:      "draining",
			response:  stageResponse(sessionpb.QuiesceStage_QUIESCE_STAGE_DRAINING),
			quiescing: true,
		},
		{
			name:      "flushing",
			response:  stageResponse(sessionpb.QuiesceStage_QUIESCE_STAGE_FLUSHING),
			quiescing: true,
		},
		{
			name:     "quiesced",
			response: stageResponse(sessionpb.QuiesceStage_QUIESCE_STAGE_QUIESCED),
		},
		{
			name:      "unknown stage",
			response:  stageResponse(sessionpb.QuiesceStage(99)),
			quiescing: true,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := quiesceResult(test.response).Quiescing; got != test.quiescing {
				t.Errorf("quiescing = %t, want %t", got, test.quiescing)
			}
		})
	}
}

type lostReplyGateway struct {
	environmentruntimepb.UnimplementedGatewayLifecycleServiceServer
	calls    atomic.Int32
	deadline chan time.Time
}

func (g *lostReplyGateway) Quiesce(ctx context.Context, req *environmentruntimepb.GatewayLifecycleServiceQuiesceRequest) (*environmentruntimepb.GatewayLifecycleServiceQuiesceResponse, error) {
	if g.calls.Add(1) == 1 {
		deadline, _ := ctx.Deadline()
		g.deadline <- deadline
	}
	if req.GetFence().GetHolder() != "owner" || req.EnvironmentUid != "uid" || req.IncarnationUid != "pod" || req.AssignmentGeneration != 7 ||
		req.AcceptedBootId != "boot" || req.Request.GetIfIdleSince().GetSeconds() != 42 {
		return nil, status.Error(codes.InvalidArgument, "missing assignment or idle guard")
	}
	return nil, status.Error(codes.Unavailable, "reply lost after acceptance")
}

func TestLifecycleGatewayDoesNotReplayLostReply(t *testing.T) {
	ca := peertlstesting.NewCA(t)
	credentials, err := ca.Issue(t, peertls.RuntimeProxyURI).ServerCredentials(peertls.EnvironmentControllerURI)
	if err != nil {
		t.Fatal(err)
	}
	server := grpc.NewServer(grpc.Creds(credentials))
	const timeout = 7 * time.Second
	g := &lostReplyGateway{deadline: make(chan time.Time, 1)}
	environmentruntimepb.RegisterGatewayLifecycleServiceServer(server, g)
	client, err := NewLifecycleGateway(grpcserver.Serve(t, server), ca.IssueClientTLS(t, peertls.EnvironmentControllerURI, peertls.EnvironmentControllerURI), "owner", timeout)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	environment := &environmentapi.Environment{UID: "uid"}
	environment.Status.Incarnation = &environmentapi.Incarnation{UID: "pod"}
	environment.Status.RuntimeAssignment = &environmentapi.RuntimeAssignment{Generation: 7, IncarnationUID: "pod", Admission: environmentapi.RuntimeDraining, AcceptedBootID: "boot"}
	idle := time.Unix(42, 0)
	if _, err := client.Quiesce(t.Context(), environment, &idle); status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("missing attempt: %v", err)
	}
	started := time.Now()
	environment.Status.QuiesceAttempt = &environmentapi.QuiesceAttempt{RunnerPodUID: "pod"}
	if _, err := client.Quiesce(t.Context(), environment, &idle); status.Code(err) != codes.Unavailable || g.calls.Load() != 1 {
		t.Fatalf("lost reply: %v, calls=%d", err, g.calls.Load())
	}
	checkRPCDeadline(t, <-g.deadline, started, timeout)
}
