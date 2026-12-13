package grpcstream

import (
	"bufio"
	"encoding/json"
	"io"
	"net/http"
	"testing"

	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
)

// GatewayStream reads one gRPC-Gateway result per line, including large worksets.
type GatewayStream struct {
	t     testing.TB
	lines *bufio.Reader
}

// Gateway checks the HTTP status. The caller still closes the response body.
func Gateway(t testing.TB, response *http.Response) *GatewayStream {
	t.Helper()
	if response.StatusCode != http.StatusOK {
		t.Fatalf("watch: HTTP %s", response.Status)
	}
	return &GatewayStream{t: t, lines: bufio.NewReader(response.Body)}
}

// Read decodes the next frame and returns the original result for wire assertions.
func (s *GatewayStream) Read(frame proto.Message) json.RawMessage {
	s.t.Helper()
	line, err := s.lines.ReadBytes('\n')
	if err != nil {
		s.t.Fatalf("read %T line: %v", frame, err)
	}
	var envelope struct {
		Result json.RawMessage `json:"result"`
	}
	if err := json.Unmarshal(line, &envelope); err != nil {
		s.t.Fatalf("decode envelope for %T: %v", frame, err)
	}
	if envelope.Result == nil {
		s.t.Fatalf("missing %T result in %.512q", frame, line)
	}
	if err := protojson.Unmarshal(envelope.Result, frame); err != nil {
		s.t.Fatalf("decode %T: %v", frame, err)
	}
	return envelope.Result
}

// WantEnd requires a finite watch to end immediately after the last result.
func (s *GatewayStream) WantEnd() {
	s.t.Helper()
	if _, err := s.lines.Peek(1); err == nil {
		s.t.Error("unexpected data after the last HTTP watch frame")
	} else if err != io.EOF {
		s.t.Errorf("read end of HTTP watch: %v", err)
	}
}
