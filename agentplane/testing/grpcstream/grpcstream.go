// Package grpcstream checks frames on a server-streaming RPC in tests.
package grpcstream

import (
	"errors"
	"io"
	"testing"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/emptypb"
)

type receiver[Frame any] interface {
	Recv() (Frame, error)
}

// Recv requires one more frame.
func Recv[Frame any](t testing.TB, stream receiver[Frame]) Frame {
	t.Helper()
	frame, err := stream.Recv()
	if err != nil {
		t.Fatalf("expected another %T frame: %v", frame, err)
	}
	return frame
}

// Snapshot reads through snapshot_complete, preserving chunk boundaries for size
// and ordering assertions. The next Recv reads the first live update.
func Snapshot[Chunk any, Frame interface {
	GetSnapshot() *Chunk
	GetSnapshotComplete() *emptypb.Empty
}](t testing.TB, stream receiver[Frame]) []*Chunk {
	t.Helper()
	var chunks []*Chunk
	for {
		frame := Recv(t, stream)
		if frame.GetSnapshotComplete() != nil {
			return chunks
		}
		chunk := frame.GetSnapshot()
		if chunk == nil {
			t.Fatalf("unexpected %T before snapshot_complete: %v", frame, frame)
		}
		chunks = append(chunks, chunk)
	}
}

// Upsert requires the next frame to carry a resource.
func Upsert[Resource any, Frame interface{ GetUpsert() *Resource }](t testing.TB, stream receiver[Frame]) *Resource {
	t.Helper()
	frame := Recv(t, stream)
	if frame.GetUpsert() == nil {
		t.Fatalf("frame %v, want an upsert", frame)
	}
	return frame.GetUpsert()
}

// WantEnd checks the very next receive. A clean end (codes.OK) must return io.EOF.
func WantEnd[Frame any](t testing.TB, what string, stream receiver[Frame], want codes.Code) {
	t.Helper()
	frame, err := stream.Recv()
	switch {
	case err == nil:
		t.Errorf("%s: frame %v, want the stream to end %v", what, frame, want)
	case errors.Is(err, io.EOF):
		if want != codes.OK {
			t.Errorf("%s: clean end, want %v", what, want)
		}
	case want == codes.OK || status.Code(err) != want:
		t.Errorf("%s: %v, want the stream to end %v", what, err, want)
	}
}
