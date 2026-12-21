package store

import (
	"testing"

	"github.com/agentydragon/ducktape/agentplane/action_service/api/contracts/action_servicepb"
	"google.golang.org/protobuf/proto"
)

func TestExecutionErrorRoundTrip(t *testing.T) {
	for number := range action_servicepb.ExecutionErrorKind_name {
		e := &action_servicepb.ExecutionError{Kind: action_servicepb.ExecutionErrorKind(number), Message: "a\x00b"}
		if number == 0 || e.Kind == action_servicepb.ExecutionErrorKind_EXECUTION_ERROR_KIND_UNKNOWN {
			if validateExecutionError(e) == nil {
				t.Errorf("accepted %v", e)
			}
			continue
		}
		if err := validateExecutionError(e); err != nil {
			t.Fatal(err)
		}
		raw, err := encodeExecutionError(e)
		if err != nil {
			t.Fatal(err)
		}
		got, err := decodeExecutionError(raw)
		if err != nil || !proto.Equal(got, e) {
			t.Fatalf("stored %v, read %v: %v", e, got, err)
		}
	}
}
