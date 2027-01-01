package processpb_test

import (
	"errors"
	"testing"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/api/processpb"
	"github.com/agentydragon/ducktape/agentplane/grpc/rpctool"
)

func TestProcessActions(t *testing.T) {
	svc := processpb.File_agentplane_controlplane_environments_api_process_service_proto.Services().ByName("ProcessService")
	methods, err := rpctool.Methods(svc)
	if err != nil {
		t.Fatal(err)
	}
	const process = `{"environment_uid":"ef001c61-80dd-4ac6-810e-70d80804de50","process_id":"test-process"}`
	calls := map[string]struct {
		read    bool
		request string
	}{
		"StartProcess":     {false, `{"environment_uid":"ef001c61-80dd-4ac6-810e-70d80804de50","argv":["/bin/sh"],"cwd":"file:///tmp","pipe_stdin":true,"idle_timeout":"30s"}`},
		"ReadProcess":      {true, `{"environment_uid":"ef001c61-80dd-4ac6-810e-70d80804de50","process_id":"test-process","offset":"3","wait":"0s","max_bytes":2}`},
		"WriteProcess":     {false, `{"environment_uid":"ef001c61-80dd-4ac6-810e-70d80804de50","process_id":"test-process","text":"exit 7\n"}`},
		"SignalProcess":    {false, process},
		"TerminateProcess": {false, process},
		"ReleaseProcess":   {false, process},
		"GetExecutor":      {true, `{"environment_uid":"ef001c61-80dd-4ac6-810e-70d80804de50"}`},
		"ListProcesses":    {true, `{"environment_uid":"ef001c61-80dd-4ac6-810e-70d80804de50"}`},
	}
	for _, m := range methods {
		call, ok := calls[m.Name]
		if !ok {
			t.Fatalf("unexpected process Action %s", m.Name)
		}
		delete(calls, m.Name)
		if m.Read != call.read {
			t.Errorf("%s: read = %t, want %t", m.Name, m.Read, call.read)
		}
		if err := m.Validate([]byte(call.request)); err != nil {
			t.Fatalf("%s: %v", m.Name, err)
		}
		for _, field := range []string{"identity_uid", "session_id", "execution_session_id"} {
			spoofed := call.request[:len(call.request)-1] + `,"` + field + `":"other"}`
			if err := m.Validate([]byte(spoofed)); !errors.Is(err, rpctool.ErrInvalidArguments) {
				t.Errorf("%s allows caller-supplied %s: %v", m.Name, field, err)
			}
		}
	}
	for name := range calls {
		t.Errorf("missing Action %s", name)
	}
}
