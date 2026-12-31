package service_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/api/environmentpb"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/client/access"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/client/observedstate"
	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	"github.com/agentydragon/ducktape/agentplane/policy/api/policypb"
	resourcepb "github.com/agentydragon/ducktape/agentplane/policy/api/resourcev1"
	"github.com/agentydragon/ducktape/agentplane/policy/client/reader"
	"github.com/agentydragon/ducktape/agentplane/watchhealth"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func TestActionAdminCanResumeAndSuspendAnotherIdentitysEnvironment(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	objects := testIdentityObjects(t, suspendedEnvironment(nil, false, observedstate.SuspendedByRequested, 7), executionUID)
	policy, _ := newExecutionIdentity(t, objects)
	const adminName = "test-env-admin"
	operator, err := policy.Policy().CreateIdentity(ctx, &policypb.CreateIdentityRequest{
		Name: adminName, Description: "test Environments admin",
		OidcLogin: &resourcepb.OidcLogin{Issuer: "https://login.test.example", Subject: adminName},
	})
	if err != nil {
		t.Fatal(err)
	}
	operatorUID := operator.GetIdentity().GetIdentity().GetUid()
	ordinary := policy.CreateIdentityAndWait(t, "test-env-ungranted")
	manager := policy.Manager()
	set, err := manager.CreatePolicySet(ctx, &policypb.CreatePolicySetRequest{
		Name: "test-env-admin",
		Spec: &resourcepb.PolicySetSpec{Grants: []*resourcepb.Grant{{
			Permission: &resourcepb.Grant_Admin{Admin: &resourcepb.AdminAccess{Services: []resourcepb.AdminAccess_Service{resourcepb.AdminAccess_SERVICE_ENVIRONMENTS}}},
		}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	binding, err := manager.CreatePolicyBinding(ctx, &policypb.CreatePolicyBindingRequest{
		Name: "test-env-admin",
		Spec: &resourcepb.PolicyBindingSpec{
			Subject:       &resourcepb.Subject{Selector: &resourcepb.Subject_Identity{Identity: &resourcepb.IdentityRef{Uid: operatorUID}}},
			PolicySetRefs: []*resourcepb.SetReference{{Uid: set.GetPolicySet().GetIdentity().GetUid()}},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	rules := access.NewIndex()
	health := watchhealth.New()
	watches := reader.NewWatches(health)
	feed, err := reader.WatchPolicy(watches, policy.Policy(), policy.Namespace(), policy.View())
	if err != nil {
		t.Fatal(err)
	}
	reader.WatchRules(feed, rules)
	watchCtx, stop := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() { defer close(done); watches.Run(watchCtx) }()
	defer func() { stop(); <-done }()
	waitAdmin := func(want bool) {
		t.Helper()
		for {
			policyChanged, healthChanged := rules.Changed(), health.Changed()
			if health.Available() && access.IsAdmin(rules, reader.Identity{UID: operatorUID}) == want {
				return
			}
			select {
			case <-policyChanged:
			case <-healthChanged:
			case <-ctx.Done():
				t.Fatalf("waiting for Environments admin grant = %v: %v", want, ctx.Err())
			}
		}
	}
	waitAdmin(true)
	harness := newIdentityHarness(t, policy, objects, nil, rules, func() error {
		if !health.Available() {
			return errors.New("Environment policy feed unavailable")
		}
		return nil
	})
	client := environmentpb.NewEnvironmentServiceClient(harness.conn)
	asAdmin := delegatedContextFor(t, auth.Identity{Name: adminName, UID: operatorUID})
	resumed, err := client.ResumeEnvironment(asAdmin, &environmentpb.ResumeEnvironmentRequest{EnvironmentUid: testEnvironmentUID})
	if err != nil || resumed.GetOutcome() != environmentpb.ResumeOutcome_RESUME_OUTCOME_REQUESTED {
		t.Fatalf("resume a requested stop as the delegated admin: %v, %v", resumed, err)
	}
	suspend := &environmentpb.SuspendEnvironmentRequest{EnvironmentUid: testEnvironmentUID}
	if _, err := client.SuspendEnvironment(delegatedContextFor(t, ordinary), suspend); status.Code(err) != codes.NotFound {
		t.Fatalf("ordinary Action suspended a foreign Environment: %v", err)
	}
	if _, err := client.SuspendEnvironment(asAdmin, suspend); err != nil || objects.environment(t).Spec.Running {
		t.Fatalf("suspend as the delegated admin: %v", err)
	}
	if _, err := manager.DeletePolicyBinding(ctx, &policypb.DeletePolicyBindingRequest{RecordUid: binding.GetBinding().GetIdentity().GetUid()}); err != nil {
		t.Fatal(err)
	}
	waitAdmin(false)
	if _, err := client.SuspendEnvironment(asAdmin, suspend); status.Code(err) != codes.NotFound {
		t.Fatalf("revoked admin retained the right to suspend: %v", err)
	}
}
