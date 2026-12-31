package main

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/agentydragon/ducktape/agentplane/action_service/api/action_servicepb"
	"github.com/agentydragon/ducktape/agentplane/grpc/actionstatus"
	"github.com/agentydragon/ducktape/agentplane/grpc/rpctool"
	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	delegationpb "github.com/agentydragon/ducktape/agentplane/proto/delegation"
	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"
	"github.com/google/uuid"
	"google.golang.org/grpc/metadata"
)

func TestReflectedWithdrawalRequiresTheSubmittingIdentity(t *testing.T) {
	service, owner, other, id := pendingActionForTools(t)
	args := json.RawMessage(`{"request_id":"` + id.String() + `"}`)
	toolFor := func(actor string) *rpctool.Tool {
		t.Helper()
		for _, tool := range service.reflectedTools(t, actor) {
			if tool.Name == "CancelActionRequest" && !tool.Read {
				return tool
			}
		}
		t.Fatal("missing withdrawal write tool")
		return nil
	}
	session := func(uid string) context.Context {
		t.Helper()
		raw, err := auth.MarshalDelegation(&delegationpb.Delegation{
			EffectiveCaller: &delegationpb.Delegation_Identity{Identity: &identitypb.Identity{Uid: uid}},
			Provenance:      &delegationpb.Delegation_Session{Session: &delegationpb.SessionProvenance{SessionId: uuid.NewString()}},
		})
		if err != nil {
			t.Fatal(err)
		}
		return metadata.AppendToOutgoingContext(t.Context(), auth.DelegationMetadataKey, string(raw))
	}
	checkRefused := func(tool *rpctool.Tool, ctx context.Context) {
		t.Helper()
		value, err := tool.Call(ctx, args)
		reply, ok := value.(actionstatus.Result)
		if err != nil || !ok || reply.RPCError.Code != "NOT_FOUND" {
			t.Fatalf("withdrawal: %v, %v; want confirmed NOT_FOUND", value, err)
		}
	}
	checkRefused(toolFor(peertls.ActionsURI), t.Context())
	direct := toolFor(peertls.CentralSamplerURI)
	checkRefused(direct, session(other.Identity.UID))
	value, err := direct.Call(session(owner.Identity.UID), args)
	if err != nil {
		t.Fatal(err)
	}
	var reply struct{ Outcome string }
	if err := json.Unmarshal(value.(json.RawMessage), &reply); err != nil || reply.Outcome != action_servicepb.CancellationOutcome_CANCELLATION_OUTCOME_CANCELLED.String() {
		t.Fatalf("owner withdrawal: %s, %v", value, err)
	}
}
