package rpc

import (
	"encoding/json"
	"testing"

	"github.com/agentydragon/ducktape/agentplane/grpc/rpctool"
	"github.com/agentydragon/ducktape/agentplane/policy/api/policypb"
	resourcepb "github.com/agentydragon/ducktape/agentplane/policy/api/resourcev1"
	"github.com/agentydragon/ducktape/agentplane/testing/grpcstream"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"
)

func testOperatorIdentityRequest() *policypb.CreateIdentityRequest {
	return &policypb.CreateIdentityRequest{
		Name: "test-operator", Description: "test operator",
		OperatorLogin: &resourcepb.OperatorLogin{Issuer: "https://test-issuer.example", Subject: "test-subject"},
	}
}

func TestOperatorIdentityLoginLifecycle(t *testing.T) {
	f := newDatabaseFixture(t)
	ctx := testContext(t)
	request := testOperatorIdentityRequest()
	request.IdempotencyKey = "test-operator-create"

	first, err := f.provider.CreateIdentity(ctx, request)
	if err != nil {
		t.Fatal(err)
	}
	identity := first.GetIdentity()
	if !proto.Equal(identity.GetSpec().GetOperatorLogin(), request.OperatorLogin) {
		t.Fatalf("created Identity = %v, want login %v", identity, request.OperatorLogin)
	}
	retry, err := f.provider.CreateIdentity(ctx, request)
	if err != nil || !proto.Equal(retry, first) {
		t.Fatalf("retried create = %v, %v; want %v", retry, err, first)
	}
	changed := proto.CloneOf(request)
	changed.OperatorLogin.Subject = "test-other-subject"
	_, err = f.provider.CreateIdentity(ctx, changed)
	wantCode(t, "changed login with same key", err, codes.AlreadyExists)

	duplicate := proto.CloneOf(request)
	duplicate.Name = "test-operator-successor"
	duplicate.IdempotencyKey = "test-successor-create"
	_, err = f.provider.CreateIdentity(ctx, duplicate)
	wantCode(t, "same live login under a different name", err, codes.AlreadyExists)

	read, err := f.app.GetIdentity(ctx, &policypb.GetIdentityRequest{Uid: identity.GetIdentity().GetUid()})
	if err != nil || !proto.Equal(read.GetIdentity(), identity) {
		t.Fatalf("GetIdentity = %v, %v; want %v", read, err, identity)
	}
	stream := watchIdentities(t, f)
	if upsert := grpcstream.Recv(t, stream).GetUpsert(); !proto.Equal(upsert, identity) {
		t.Fatalf("WatchIdentities upsert = %v; want %v", upsert, identity)
	}

	f.deleteIdentity(t, identity)
	successor, err := f.provider.CreateIdentity(ctx, duplicate)
	if err != nil || successor.GetIdentity().GetIdentity().GetUid() == identity.GetIdentity().GetUid() {
		t.Fatalf("reuse login after deletion = %v, %v; want a new Identity", successor, err)
	}
}

func TestOperatorIdentityCannotBeClaimed(t *testing.T) {
	f := newDatabaseFixture(t)
	created, err := f.provider.CreateIdentity(testContext(t), testOperatorIdentityRequest())
	if err != nil {
		t.Fatal(err)
	}
	operator := created.GetIdentity()
	plain := f.create(t, "test-plain")
	for _, owner := range []ClaimOwnerKind{ClaimOwnerEnvironment, ClaimOwnerSession, ClaimOwnerConnection} {
		t.Run(string(owner), func(t *testing.T) {
			ctx := testContext(t)
			uid := operator.GetIdentity().GetUid()
			claim := &policypb.RegisterIdentityClaimRequest{IdentityUid: uid, ClaimKey: "test-owner-object"}
			_, err := f.owners[owner].RegisterIdentityClaim(ctx, claim)
			wantCode(t, "operator claim", err, codes.FailedPrecondition)
			f.claim(t, owner, plain, claim.GetClaimKey())

			stream, err := f.owners[owner].SyncIdentityClaims(ctx)
			if err != nil {
				t.Fatal(err)
			}
			ineligible := &policypb.IdentityClaim{IdentityUid: uid, ClaimKey: claim.GetClaimKey()}
			eligible := &policypb.IdentityClaim{IdentityUid: plain.GetIdentity().GetUid(), ClaimKey: claim.GetClaimKey()}
			if err := stream.Send(&policypb.SyncIdentityClaimsRequest{Claims: []*policypb.IdentityClaim{eligible, ineligible}, Last: true}); err != nil {
				t.Fatal(err)
			}
			result, err := stream.CloseAndRecv()
			if err != nil {
				t.Fatal(err)
			}
			if gone := result.GetGone(); len(gone) != 1 || !proto.Equal(gone[0], ineligible) {
				t.Fatalf("sync gone = %v, want %v", gone, ineligible)
			}
		})
	}
	if err := f.tryDelete(t, operator, true); err != nil {
		t.Fatalf("operator claim was stored: %v", err)
	}
	wantCode(t, "plain Identity claims still block deletion", f.tryDelete(t, plain, true), codes.FailedPrecondition)
}

func TestCreateIdentityActionOmitsOperatorLogin(t *testing.T) {
	service := policypb.File_agentplane_policy_api_policy_service_proto.Services().ByName("PolicyService")
	methods, err := rpctool.Methods(service)
	if err != nil {
		t.Fatal(err)
	}
	for _, method := range methods {
		if method.Name != "CreateIdentity" {
			continue
		}
		var schema struct {
			Properties           map[string]json.RawMessage
			AdditionalProperties *bool
		}
		if err := json.Unmarshal(method.Schema, &schema); err != nil {
			t.Fatal(err)
		}
		if schema.Properties["name"] == nil || schema.Properties["description"] == nil ||
			schema.Properties["operator_login"] != nil || schema.AdditionalProperties == nil || *schema.AdditionalProperties {
			t.Fatalf("CreateIdentity Action schema must reject operator_login: %s", method.Schema)
		}
		return
	}
	t.Fatal("CreateIdentity Action is missing")
}
