// Package actionwatch checks receipts on a single WatchActionRequest stream.
package actionwatch

import (
	"errors"

	pb "github.com/agentydragon/ducktape/agentplane/action_service/api/action_servicepb"
	"google.golang.org/grpc"
)

// Frame separates a malformed receipt from a stream failure. Receipt is the
// actual payload, even if the server sent a different request.
type Frame struct {
	Receipt       *pb.ActionRequest
	ValidationErr error
}

// Recv reads one frame. It returns stream errors (including EOF) unchanged
// so the host can decide when to stop waiting or reconnect.
func Recv(stream grpc.ServerStreamingClient[pb.WatchActionRequestResponse], requestID string) (Frame, error) {
	response, err := stream.Recv()
	if err != nil {
		return Frame{}, err
	}
	frame := Frame{Receipt: response.GetActionRequest()}
	switch {
	case frame.Receipt == nil:
		frame.ValidationErr = errors.New("Action Service watch returned an empty receipt")
	case frame.Receipt.GetId() != requestID:
		frame.ValidationErr = errors.New("Action Service watch returned a different request")
	}
	return frame, nil
}
