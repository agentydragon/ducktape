package executorhistory

import (
	"fmt"
	"testing"

	"github.com/agentydragon/ducktape/agentplane/env/api/executorpb"
	eventpb "github.com/agentydragon/ducktape/agentplane/proto/event"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/executorintent"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/intentrecord"
	"github.com/google/uuid"
	"google.golang.org/protobuf/proto"
)

func TestRequestedEnvironmentUsesOpenIntent(t *testing.T) {
	uid := uuid.New()
	open := &executorintent.Request{Operation: &executorintent.Request_OpenSession{
		OpenSession: &executorpb.OpenSessionRequest{EnvironmentUid: uid.String()},
	}}
	process := &executorintent.Request{Operation: &executorintent.Request_StartProcess{
		StartProcess: &executorpb.StartProcessRequest{ExecutionSessionId: uuid.NewString()},
	}}
	for _, tc := range []struct {
		name, direction string
		want            uuid.UUID
		request         *executorintent.Request
	}{
		{"open", "dispatch", uid, open},
		{"response evidence", "result", uuid.Nil, open},
		{"process handle", "dispatch", uuid.Nil, process},
	} {
		t.Run(tc.name, func(t *testing.T) {
			payload, err := proto.Marshal(tc.request)
			if err != nil {
				t.Fatal(err)
			}
			record := &eventpb.BoundaryRecord{
				Boundary: "executor", Direction: tc.direction, FragmentCount: 1,
				MediaType: "application/x-protobuf; messageType=agentplane.sampler.internal.executorintent.Request",
				Payload:   payload,
			}
			if got := RequestedEnvironment(record); got != tc.want {
				t.Fatalf("RequestedEnvironment = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestProcessToolEnvironment(t *testing.T) {
	uid := uuid.New()
	for _, tc := range []struct {
		name, namespace, args string
		want                  uuid.UUID
	}{
		{"proto name", "processes", fmt.Sprintf(`{"arguments":{"environment_uid":%q}}`, uid), uid},
		{"JSON name", "processes", fmt.Sprintf(`{"arguments":{"environmentUid":%q}}`, uid), uid},
		{"unrelated namespace", "test-other", fmt.Sprintf(`{"arguments":{"environment_uid":%q}}`, uid), uuid.Nil},
		{"missing wrapper", "processes", fmt.Sprintf(`{"environment_uid":%q}`, uid), uuid.Nil},
		{"malformed request", "processes", `{"arguments":`, uuid.Nil},
		{"noncanonical UID", "processes", fmt.Sprintf(`{"arguments":{"environment_uid":"{%s}"}}`, uid), uuid.Nil},
		{"ambiguous fields", "processes", fmt.Sprintf(`{"arguments":{"environmentUid":%q,"environment_uid":%q}}`, uid, uuid.New()), uuid.Nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			request := &intentrecord.ToolRequest{ToolNamespace: &tc.namespace, ToolName: "StartProcess", Input: []byte(tc.args)}
			payload, err := proto.Marshal(request)
			if err != nil {
				t.Fatal(err)
			}
			if got := ProcessToolEnvironment(payload); got != tc.want {
				t.Fatalf("target = %s, want %s", got, tc.want)
			}
		})
	}
}
