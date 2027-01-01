// Package actionwatch checks receipts on a single WatchActionRequest stream.
package actionwatch

import (
	"errors"

	pb "github.com/agentydragon/ducktape/agentplane/action_service/api/action_servicepb"
	"google.golang.org/grpc"
)

var (
	ErrEmptyReceipt = errors.New("Action Service watch returned an empty receipt")
	ErrWrongRequest = errors.New("Action Service watch returned a different request")
)

// Recv returns only receipts for requestID. It passes stream errors (including EOF) through unchanged
// so the host can decide when to stop waiting or reconnect.
func Recv(stream grpc.ServerStreamingClient[pb.WatchActionRequestResponse], requestID string) (*pb.ActionRequest, error) {
	response, err := stream.Recv()
	if err != nil {
		return nil, err
	}
	receipt := response.GetActionRequest()
	if receipt == nil {
		return nil, ErrEmptyReceipt
	}
	if receipt.GetId() != requestID {
		return nil, ErrWrongRequest
	}
	return receipt, nil
}
