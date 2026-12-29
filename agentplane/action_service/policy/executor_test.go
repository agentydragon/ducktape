package policy_test

import (
	"context"
	"testing"

	"github.com/agentydragon/ducktape/agentplane/action_service/client/executionprofile"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/store"
	serviceexectest "github.com/agentydragon/ducktape/agentplane/action_service/testing/serviceexec"
	"github.com/agentydragon/ducktape/agentplane/policy/api/policypb"
	"google.golang.org/grpc"
	"google.golang.org/protobuf/proto"
)

type recorder struct {
	grpc.ClientConnInterface
	method  string
	request proto.Message
}

func (r *recorder) Invoke(_ context.Context, method string, args, reply any, _ ...grpc.CallOption) error {
	r.method = method
	r.request = args.(proto.Message)
	return nil
}

func TestIdentityActions(t *testing.T) {
	const uid = serviceexectest.CommandID
	conn := &recorder{}
	exec, err := serviceexectest.Compile("policy", nil, conn)
	if err != nil {
		t.Fatal(err)
	}
	if len(exec.Actions()) != 2 {
		t.Fatalf("unexpected actions %v", exec.Actions())
	}
	for _, tc := range []struct {
		name, method string
		args         map[string]any
		want, got    proto.Message
	}{
		{
			"create_identity", policypb.PolicyService_CreateIdentity_FullMethodName,
			map[string]any{"name": "worker", "description": "test", "idempotency_key": "attempt-1"},
			&policypb.CreateIdentityRequest{Name: "worker", Description: "test", IdempotencyKey: "attempt-1"},
			&policypb.CreateIdentityRequest{},
		},
		{
			"delete_identity", policypb.PolicyService_DeleteIdentity_FullMethodName,
			map[string]any{"uid": uid, "validate_only": true},
			&policypb.DeleteIdentityRequest{Uid: uid, ValidateOnly: true},
			&policypb.DeleteIdentityRequest{},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if exec.SupportsExecutionProfile(tc.name, executionprofile.CallerIdentity) {
				t.Fatal("offered caller authority with only a service connection")
			}
			conn.method = ""
			req := serviceexectest.RequestForGroup("policy", tc.name, tc.args)
			for _, profile := range []*executionprofile.Profile{nil, {Mode: executionprofile.CallerIdentity}} {
				req.ExecutionProfile = profile
				if outcome, err := exec.Attempt(t.Context(), req); err != nil || outcome.State != store.ExecutionFailed || conn.method != "" {
					t.Fatalf("unexpected attempt for profile %v: %+v, %v, method %q", profile, outcome, err, conn.method)
				}
			}
			req.ExecutionProfile = &executionprofile.Profile{Mode: executionprofile.ActionService}
			outcome, err := exec.Attempt(t.Context(), req)
			if err != nil || outcome.State != store.ExecutionSucceeded || conn.method != tc.method {
				t.Fatalf("attempt %+v, %v, method %q", outcome, err, conn.method)
			}
			raw, err := proto.Marshal(conn.request)
			if err != nil {
				t.Fatal(err)
			}
			if err := proto.Unmarshal(raw, tc.got); err != nil || !proto.Equal(tc.got, tc.want) {
				t.Fatalf("request %v, want %v: %v", tc.got, tc.want, err)
			}
		})
	}
	if err := exec.Actions()["delete_identity"].CheckArguments(t.Context(), map[string]any{"name": "worker"}); err == nil {
		t.Fatal("accepted name-only delete")
	}
}
