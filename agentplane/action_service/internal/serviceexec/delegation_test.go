package serviceexec

import (
	"testing"

	"github.com/agentydragon/ducktape/agentplane/action_service/api/action_servicepb"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/store"
	"github.com/google/uuid"
)

func TestNamedIdentityReplacesOnlyTheEffectiveCaller(t *testing.T) {
	owner, acting := uuid.NewString(), uuid.NewString()
	request := store.ExecutionRequest{
		Caller: store.IdentityCaller{Identity: store.Identity{UID: owner}}, ActingIdentityUID: &acting,
		RequestID: uuid.New(), ExecutionID: uuid.New(),
		ExecutionProfile: &action_servicepb.ExecutionProfile{Mode: action_servicepb.ExecutionProfileMode_EXECUTION_PROFILE_MODE_CALLER_IDENTITY},
	}
	check := func(wantUID string) {
		t.Helper()
		delegation, err := delegationEnvelope(request)
		if err != nil {
			t.Fatal(err)
		}
		if delegation.GetIdentity().GetUid() != wantUID ||
			delegation.GetAction().GetRequestId() != request.RequestID.String() ||
			delegation.GetAction().GetExecutionId() != request.ExecutionID.String() {
			t.Fatalf("delegation: %v, want UID %q and original Action provenance", delegation, wantUID)
		}
	}
	check(acting)
	request.ActingIdentityUID = nil
	check(owner)
}
