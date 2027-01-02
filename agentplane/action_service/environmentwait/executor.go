// Package environmentwait offers a bounded read of an Environment watch under the admitted caller.
package environmentwait

import (
	"context"
	"encoding/json"
	"time"

	"github.com/agentydragon/ducktape/agentplane/action_service/internal/admission/catalog"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/serviceexec"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/api/environmentpb"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/client/readiness"
	"github.com/google/uuid"
	"google.golang.org/grpc"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/encoding/protojson"
)

const waitAction = "wait_for_ready"

type waitArgs struct {
	EnvironmentUID uuid.UUID `json:"environment_uid" jsonschema_description:"Exact Environment UID to watch. This does not grant access to it."`
	WaitSeconds    float64   `json:"wait_seconds" jsonschema:"exclusiveMinimum=0" jsonschema_description:"Maximum wait in seconds, capped by the Action's configured endpoint request budget."`
}

type result struct {
	Outcome     readiness.Outcome `json:"outcome"`
	Environment json.RawMessage   `json:"environment,omitempty"`
	SourceError json.RawMessage   `json:"source_error,omitempty"`
}

func RegisterWait(group *serviceexec.Group, patternBudget, waitBudget time.Duration) error {
	wait, err := catalog.NewServiceInput[waitArgs](patternBudget, waitAction,
		"Watch one exact Environment UID until its observed readiness is READY or the wait ends. Resume acceptance does not mean readiness. Returns ready, not_ready, target_gone (missing or no longer visible), or source_error. This wait does not resume the Environment.",
		"Wait for Environment readiness", &catalog.ToolAnnotations{ReadOnlyHint: new(true)})
	if err != nil {
		return err
	}
	return group.Register(waitAction, wait.Definition(), func(ctx context.Context, conn grpc.ClientConnInterface, raw json.RawMessage) (any, error) {
		var args waitArgs
		if err := json.Unmarshal(raw, &args); err != nil {
			return nil, catalog.ErrInvalidArguments
		}
		budget := waitBudget
		if args.WaitSeconds < budget.Seconds() {
			budget = time.Duration(args.WaitSeconds * float64(time.Second))
		}
		ctx, cancel := context.WithTimeout(ctx, budget)
		defer cancel()
		followed := readiness.Wait(ctx, environmentpb.NewEnvironmentServiceClient(conn), args.EnvironmentUID.String())
		answer := result{Outcome: followed.Outcome}
		var err error
		if environment := followed.Last.GetEnvironment(); environment != nil {
			answer.Environment, err = (protojson.MarshalOptions{UseProtoNames: true}).Marshal(environment)
			if err != nil {
				return nil, err
			}
		}
		if followed.Outcome == readiness.SourceError {
			// Keep opaque status details even when this process has not linked their proto types.
			answer.SourceError, err = json.Marshal(status.Convert(followed.Err).Proto())
			if err != nil {
				return nil, err
			}
		}
		return answer, nil
	})
}
