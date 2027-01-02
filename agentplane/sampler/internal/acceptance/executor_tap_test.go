package acceptance

import (
	"context"
	"slices"
	"strings"
	"sync"

	"github.com/agentydragon/ducktape/agentplane/env/api/executorpb"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
)

// executorTap sits in front of the native executor. It records the sessions the Sampler opens and the processes it
// starts and reads, and can lose a completed reply, as a dropped connection would after the executor acted.
type executorTap struct {
	mu         sync.Mutex
	sessions   []openedSession
	starts     []*executorpb.StartProcessRequest
	reads      []*executorpb.ReadProcessRequest
	lost       []proto.Message
	lose       func(request, response proto.Message) bool
	losses     int
	beforeOpen func(context.Context, *executorpb.OpenSessionRequest) error
}

func (tap *executorTap) interceptOpen(beforeOpen func(context.Context, *executorpb.OpenSessionRequest) error) {
	tap.mu.Lock()
	defer tap.mu.Unlock()
	tap.beforeOpen = beforeOpen
}

// openedSession is an OpenSession request and the status response that answered it.
type openedSession struct {
	request *executorpb.OpenSessionRequest
	status  *executorpb.OpenSessionResponse
}

// loseReplies loses up to count completed StartProcess or ReadProcess replies that matches selects.
func (tap *executorTap) loseReplies(count int, matches func(request, response proto.Message) bool) {
	tap.mu.Lock()
	defer tap.mu.Unlock()
	tap.lose, tap.losses = matches, count
}

func (tap *executorTap) unary(ctx context.Context, request any, _ *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (any, error) {
	tap.mu.Lock()
	switch request := request.(type) {
	case *executorpb.StartProcessRequest:
		tap.starts = append(tap.starts, request)
	case *executorpb.ReadProcessRequest:
		tap.reads = append(tap.reads, request)
	}
	lose, losses := tap.lose, tap.losses
	tap.mu.Unlock()
	response, err := handler(ctx, request)
	if err != nil || losses == 0 {
		return response, err
	}
	switch request.(type) {
	case *executorpb.StartProcessRequest, *executorpb.ReadProcessRequest:
	default:
		return response, nil
	}
	if !lose(request.(proto.Message), response.(proto.Message)) {
		return response, nil
	}
	tap.mu.Lock()
	defer tap.mu.Unlock()
	if tap.losses == 0 {
		return response, nil
	}
	tap.losses--
	tap.lost = append(tap.lost, request.(proto.Message))
	return nil, status.Error(codes.Unavailable, "test lost the reply after the executor acted")
}

func (tap *executorTap) stream(server any, stream grpc.ServerStream, _ *grpc.StreamServerInfo, handler grpc.StreamHandler) error {
	return handler(server, &tappedStream{ServerStream: stream, tap: tap})
}

type tappedStream struct {
	grpc.ServerStream
	tap     *executorTap
	request *executorpb.OpenSessionRequest
}

func (s *tappedStream) RecvMsg(message any) error {
	err := s.ServerStream.RecvMsg(message)
	if request, ok := message.(*executorpb.OpenSessionRequest); ok && err == nil {
		s.request = request
		s.tap.mu.Lock()
		beforeOpen := s.tap.beforeOpen
		s.tap.mu.Unlock()
		if beforeOpen != nil {
			return beforeOpen(s.Context(), request)
		}
	}
	return err
}

func (s *tappedStream) SendMsg(message any) error {
	if response, ok := message.(*executorpb.OpenSessionResponse); ok && response.GetStatus() != nil {
		s.tap.mu.Lock()
		s.tap.sessions = append(s.tap.sessions, openedSession{request: s.request, status: proto.CloneOf(response)})
		s.tap.mu.Unlock()
	}
	return s.ServerStream.SendMsg(message)
}

// startedProcesses lists the IDs of the processes started with marker in their argv.
func (tap *executorTap) startedProcesses(marker string) []string {
	tap.mu.Lock()
	defer tap.mu.Unlock()
	var started []string
	for _, start := range tap.starts {
		if slices.ContainsFunc(start.GetArgv(), func(argument string) bool { return strings.Contains(argument, marker) }) {
			started = append(started, start.GetProcessId())
		}
	}
	return started
}

// readsOf lists the reads of processID in arrival order.
func (tap *executorTap) readsOf(processID string) []*executorpb.ReadProcessRequest {
	tap.mu.Lock()
	defer tap.mu.Unlock()
	var reads []*executorpb.ReadProcessRequest
	for _, read := range tap.reads {
		if read.GetProcessId() == processID {
			reads = append(reads, read)
		}
	}
	return reads
}

func (tap *executorTap) lostReplies() []proto.Message {
	tap.mu.Lock()
	defer tap.mu.Unlock()
	return slices.Clone(tap.lost)
}

func (tap *executorTap) openedSessions() []openedSession {
	tap.mu.Lock()
	defer tap.mu.Unlock()
	return slices.Clone(tap.sessions)
}

// readOutput is the output a ReadProcess reply carries.
func readOutput(response proto.Message) string {
	var output strings.Builder
	for _, chunk := range response.(*executorpb.ReadProcessResponse).GetChunks() {
		output.Write(chunk.GetData())
	}
	return output.String()
}
