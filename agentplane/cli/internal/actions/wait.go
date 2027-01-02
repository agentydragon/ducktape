package actions

import (
	"context"
	"errors"
	"io"
	"time"

	"github.com/agentydragon/ducktape/agentplane/action_service/api/action_servicepb"
	"github.com/agentydragon/ducktape/agentplane/action_service/client/actionstate"
	"github.com/agentydragon/ducktape/agentplane/cli/internal/invocation"
	"github.com/agentydragon/ducktape/agentplane/internal/contextwait"
	"github.com/sethvargo/go-retry"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
)

func checkedReceipt(message *action_servicepb.ActionRequest) (*action_servicepb.ActionRequest, error) {
	if message == nil {
		return nil, invocation.InvalidResponse("response has no Action request")
	}
	if !actionstate.Valid(message.GetState()) {
		return nil, invocation.InvalidResponse("unrecognized Action state %q", message.GetState())
	}
	return message, nil
}

// waitUntil is a condition on a receipt, in the Action Service's own terms.
type waitUntil action_servicepb.WatchUntil

const (
	untilDecision waitUntil = waitUntil(action_servicepb.WatchUntil_WATCH_UNTIL_DECISION)
	untilTerminal waitUntil = waitUntil(action_servicepb.WatchUntil_WATCH_UNTIL_TERMINAL)
)

func parseUntil(value string) (waitUntil, error) {
	switch value {
	case "decision":
		return untilDecision, nil
	case "terminal":
		return untilTerminal, nil
	default:
		return 0, invocation.UsageFailure("--until must be decision or terminal")
	}
}

func (u waitUntil) holds(state action_servicepb.ActionState) bool {
	if u == untilDecision {
		return actionstate.Decided(state)
	}
	return actionstate.Terminal(state)
}

// exitStatus is what a state that holds exits with. It never derives success from the result.
func exitStatus(state action_servicepb.ActionState) (int, error) {
	switch state {
	case action_servicepb.ActionState_ACTION_STATE_SUCCEEDED,
		action_servicepb.ActionState_ACTION_STATE_ALLOWED,
		action_servicepb.ActionState_ACTION_STATE_DISPATCHING,
		action_servicepb.ActionState_ACTION_STATE_RUNNING:
		return 0, nil
	case action_servicepb.ActionState_ACTION_STATE_DENIED:
		return invocation.ExitDenied, nil
	case action_servicepb.ActionState_ACTION_STATE_FAILED:
		return invocation.ExitFailed, nil
	case action_servicepb.ActionState_ACTION_STATE_CANCELLED:
		return invocation.ExitCancelled, nil
	case action_servicepb.ActionState_ACTION_STATE_EXECUTION_UNKNOWN:
		return invocation.ExitExecutionUnknown, nil
	default:
		return 0, invocation.InvalidResponse("unrecognized Action state %q", state)
	}
}

// Keep the exact response for output and the selected request for checking state.
type observedReceipt struct {
	response proto.Message
	receipt  *action_servicepb.ActionRequest
}

func observe(response proto.Message, request *action_servicepb.ActionRequest) (*observedReceipt, error) {
	receipt, err := checkedReceipt(request)
	if err != nil {
		return nil, err
	}
	return &observedReceipt{response: response, receipt: receipt}, nil
}

func (t target) read(ctx context.Context, client action_servicepb.ActionServiceClient) (*observedReceipt, error) {
	id := t.id
	if id == "" {
		var err error
		id, err = lookupByKey(ctx, client, t.key)
		if err != nil {
			return nil, err
		}
	}

	response, err := client.GetActionRequest(ctx, &action_servicepb.GetActionRequestRequest{RequestId: id})
	if err != nil {
		return nil, invocation.GRPCFailure(ctx, err)
	}
	return observe(response, response.GetActionRequest())
}

// lookupByKey resolves the request ID submitted under an idempotency key.
func lookupByKey(ctx context.Context, client action_servicepb.ActionServiceClient, key string) (string, error) {
	response, err := client.QueryActionRequests(ctx, &action_servicepb.QueryActionRequestsRequest{IdempotencyKey: &key})
	if err != nil {
		return "", invocation.GRPCFailure(ctx, err)
	}
	switch len(response.GetActionRequests()) {
	case 0:
		return "", invocation.ClientFailure(invocation.ExitNotFound, "NOT_FOUND", "no Action request was submitted under idempotency key %q", key)
	case 1:
		id := response.GetActionRequests()[0].GetId()
		if id == "" {
			return "", invocation.InvalidResponse("Action request under the idempotency key has no ID")
		}
		return id, nil
	default:
		return "", invocation.InvalidResponse("%d requests under one idempotency key", len(response.GetActionRequests()))
	}
}

// await retries the initial read only while the command has a deadline.
func (t target) await(ctx context.Context, client action_servicepb.ActionServiceClient, until waitUntil) (*observedReceipt, error) {
	_, bounded := ctx.Deadline()
	var failures uint64
	for {
		last, err := t.read(ctx, client)
		if err == nil {
			return watchReceipt(ctx, client, until, last)
		}
		var failed *invocation.Failure
		if !errors.As(err, &failed) || failed.Exit != invocation.ExitTransient || !bounded || ctx.Err() != nil {
			return nil, err
		}
		pause(ctx, failures, failed)
		failures++
	}
}

// A watch starts with the current receipt, so a change since the read or submission cannot be lost.
func watchReceipt(ctx context.Context, client action_servicepb.ActionServiceClient, until waitUntil, last *observedReceipt) (*observedReceipt, error) {
	_, bounded := ctx.Deadline()
	if until.holds(last.receipt.GetState()) || !bounded {
		return last, nil
	}
	var failures uint64
	var lastFailure error
	for {
		if ctx.Err() == context.Canceled {
			return last, invocation.ErrInterrupted
		}
		if invocation.DeadlineElapsed(ctx) {
			return last, lastFailure
		}
		stream, err := client.WatchActionRequest(ctx, &action_servicepb.WatchActionRequestRequest{
			RequestId: last.receipt.GetId(), Until: action_servicepb.WatchUntil(until),
		})
		sawFrame := false
		for err == nil {
			var frame *action_servicepb.WatchActionRequestResponse
			frame, err = stream.Recv()
			if errors.Is(err, io.EOF) {
				return last, invocation.InvalidResponse("WatchActionRequest ended before the condition held")
			}
			if err != nil {
				break
			}
			sawFrame = true
			last, err = observe(frame, frame.GetActionRequest())
			if err != nil {
				return nil, err
			}
			lastFailure, failures = nil, 0
			if until.holds(last.receipt.GetState()) {
				return last, nil
			}
		}
		if ctx.Err() == context.Canceled {
			return last, invocation.ErrInterrupted
		}
		if invocation.DeadlineElapsed(ctx) {
			return last, lastFailure
		}
		if sawFrame && status.Code(err) == codes.Unauthenticated {
			// A projected token can expire during a watch. Reopening lets the egress sidecar
			// supply its current token. A refusal before the next frame is final.
			continue
		}
		rpcErr := invocation.GRPCFailure(ctx, err)
		var failed *invocation.Failure
		if !errors.As(rpcErr, &failed) || failed.Exit != invocation.ExitTransient {
			return last, rpcErr
		}
		lastFailure = rpcErr
		pause(ctx, failures, failed)
		failures++
	}
}

var waitBackoff = retry.WithCappedDuration(4*time.Second, retry.NewExponential(250*time.Millisecond))

// pause sleeps before the next attempt, for as long as the service asked if it did.
func pause(ctx context.Context, attempt uint64, after *invocation.Failure) {
	delay, _ := waitBackoff(attempt)
	if after.RetryAfterSeconds != nil {
		delay = max(delay, time.Duration(*after.RetryAfterSeconds)*time.Second)
	}
	_ = contextwait.Wait(ctx, delay)
}

// finish prints the receipt a wait ended with and exits as its state says: 10 when the condition
// had not held by the deadline.
func (a *commands) finish(last *observedReceipt, until waitUntil) error {
	if last == nil {
		return invocation.InvalidResponse("wait ended without a receipt")
	}
	code := invocation.ExitDeadline
	if until.holds(last.receipt.GetState()) {
		var err error
		if code, err = exitStatus(last.receipt.GetState()); err != nil {
			return err
		}
	}
	if err := invocation.ShowProto(a.Invocation, []proto.Message{last.response}, protojson.MarshalOptions{}); err != nil {
		return err
	}
	return invocation.ExitWith(code)
}

// afterWait is the end of a wait that returned an error. A wait that lost the service after it had
// read a receipt prints that receipt, the one error exit that carries stdout.
func (a *commands) afterWait(last *observedReceipt, err error) error {
	var failed *invocation.Failure
	if last != nil && errors.As(err, &failed) && failed.Exit == invocation.ExitTransient {
		if printErr := invocation.ShowProto(a.Invocation, []proto.Message{last.response}, protojson.MarshalOptions{}); printErr != nil {
			return printErr
		}
	}
	return err
}
