package service

import (
	"errors"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/policy/api/policypb"
	resourcepb "github.com/agentydragon/ducktape/agentplane/policy/api/resourcev1"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/api/environmentpb"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/client/access"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/environmentapi"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/resume"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/lifecycle"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/runtimeconfig"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/durationpb"
)

func TestIdentityResumeProjectionAndDelegatedAdmissionFollowCurrentGrant(t *testing.T) {
	environment := environmentObject(environmentUID)
	environment.Spec.Identity = &environmentapi.IdentityRef{}
	objects := readerWithEnvironments(t, environment)
	policy := newPolicy(t)
	identity := policy.CreateIdentityAndWait(t, "test-agent")
	environment.Spec.Identity.UID = identity.UID
	objects.record(t, environment)
	rules := access.NewIndex()
	rules.PutIdentity(identity.UID)
	var policyError error
	manager, err := resume.NewManager(lifecycle.Options{
		Namespace: discoveryNamespace, Objects: objects.objects, Records: objects.records(), Identities: policy.View(),
		EnvironmentRules: rules, PolicyReady: func() error { return policyError },
	})
	if err != nil {
		t.Fatal(err)
	}
	rpc := serveIdentityDiscoveryWithLifecycle(t, policy, objects, runtimeconfig.Catalog{}, nil, manager)
	ctx := delegatedServiceContext(t, peertls.ActionsURI, identity)
	target := &identitypb.EnvironmentTarget{Namespace: environment.Namespace, Name: environment.Name, Uid: string(environment.UID)}
	get := &environmentpb.GetEnvironmentRequest{EnvironmentUid: target.GetUid()}
	viewResponse, err := rpc.GetEnvironment(ctx, get)
	view := viewResponse.GetEnvironment()
	if err != nil || view.GetActions().GetResumeEligibility() != nil || view.GetActions().GetResumeToken() != "" {
		t.Fatalf("ungranted projection = %v, %v", view, err)
	}
	token := lifecycle.NewResumeToken(target, environment.Spec.WakeGeneration)
	request := &environmentpb.ResumeEnvironmentRequest{EnvironmentUid: target.GetUid(), ResumeToken: token}
	if _, err := rpc.ResumeEnvironment(ctx, request); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("ungranted own resume = %v", err)
	}
	const policySetUID = "00000000-0000-4000-8000-00000000000d"
	rules.PutPolicySet(&policypb.PolicySet{Identity: &policypb.PolicyResourceIdentity{Name: "test-resume", Uid: policySetUID}, Spec: &resourcepb.PolicySetSpec{Grants: []*resourcepb.Grant{{Permission: &resourcepb.Grant_Environment{Environment: &resourcepb.EnvironmentAccess{Operations: []resourcepb.EnvironmentAccess_Operation{resourcepb.EnvironmentAccess_OPERATION_RESUME}, Environments: []*resourcepb.EnvironmentSelector{{BoundIdentity: &resourcepb.BoundIdentitySelector{Self: true}}}}}}}}})
	rules.PutBinding(&policypb.PolicyBinding{Identity: &policypb.PolicyResourceIdentity{Name: "test-binding"}, Spec: &resourcepb.PolicyBindingSpec{Subject: &resourcepb.Subject{Selector: &resourcepb.Subject_Identity{Identity: &resourcepb.IdentityRef{Uid: identity.UID}}}, PolicySetRefs: []*resourcepb.SetReference{{Uid: policySetUID}}}})
	viewResponse, err = rpc.GetEnvironment(ctx, get)
	view = viewResponse.GetEnvironment()
	if err != nil || view.GetActions().GetResumeToken() != token || view.GetActions().GetWakeGeneration() != environment.Spec.WakeGeneration {
		t.Fatalf("granted projection = %v, %v", view, err)
	}
	if _, err := rpc.ResumeEnvironment(ctx, request); err != nil {
		t.Fatalf("granted delegated resume = %v", err)
	}
	rules.DeleteBinding("test-binding")
	viewResponse, err = rpc.GetEnvironment(ctx, get)
	view = viewResponse.GetEnvironment()
	if err != nil || view.GetActions().GetResumeToken() != "" || view.GetActions().GetResumeEligibility() != nil {
		t.Fatalf("revoked projection = %v, %v", view, err)
	}
	if _, err := rpc.ResumeEnvironment(ctx, request); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("revoked resume = %v", err)
	}
	policyError = errors.New("test policy watch unavailable")
	viewResponse, err = rpc.GetEnvironment(ctx, get)
	view = viewResponse.GetEnvironment()
	if err != nil || view.GetActions().GetResumeToken() != "" {
		t.Fatalf("self-read during policy failure = %v, %v", view, err)
	}
	if _, err := rpc.ResumeEnvironment(ctx, request); status.Code(err) != codes.Unavailable {
		t.Fatalf("resume during policy failure = %v", err)
	}
}

func TestDelegatedEnvironmentRead(t *testing.T) {
	environment := environmentObject(environmentUID)
	environment.Spec.Identity = &environmentapi.IdentityRef{}
	objects := readerWithEnvironments(t, environment)
	policy := newPolicy(t)
	worker := policy.CreateIdentityAndWait(t, "test-agent")
	identity := policy.CreateIdentityAndWait(t, "test-parent")
	environment.Spec.Identity.UID = worker.UID
	objects.record(t, environment)
	rules := access.NewIndex()
	rules.PutIdentity(identity.UID)
	var policyError error
	manager, err := resume.NewManager(lifecycle.Options{
		Namespace: discoveryNamespace, Objects: objects.objects, Records: objects.records(), Identities: policy.View(),
		EnvironmentRules: rules, PolicyReady: func() error { return policyError },
	})
	if err != nil {
		t.Fatal(err)
	}
	rpc := serveIdentityDiscoveryWithLifecycle(t, policy, objects, runtimeconfig.Catalog{}, nil, manager)
	ctx := delegatedServiceContext(t, peertls.ActionsURI, identity)
	target := &identitypb.EnvironmentTarget{Namespace: environment.Namespace, Name: environment.Name, Uid: string(environment.UID)}
	get := &environmentpb.GetEnvironmentRequest{EnvironmentUid: target.GetUid()}

	check := func(visible bool) {
		t.Helper()
		page, err := rpc.ListEnvironments(ctx, &environmentpb.ListEnvironmentsRequest{Limit: 1})
		if err != nil || (len(page.Items) == 1) != visible || page.GetNextPageToken() != "" {
			t.Fatalf("list visible=%t: %v %v", visible, page, err)
		}
		viewResponse, err := rpc.GetEnvironment(ctx, get)
		view := viewResponse.GetEnvironment()
		if !visible {
			if status.Code(err) != codes.NotFound {
				t.Fatalf("hidden get: %v %v", view, err)
			}
			return
		}
		if err != nil || view.GetUid() != target.Uid || view.GetActions().GetResumeToken() != "" {
			t.Fatalf("read-only get: %v %v", view, err)
		}
	}
	check(false)
	const setUID = "00000000-0000-4000-8000-00000000000d"
	rules.PutBinding(&policypb.PolicyBinding{Identity: &policypb.PolicyResourceIdentity{Name: "test-binding"}, Spec: &resourcepb.PolicyBindingSpec{Subject: &resourcepb.Subject{Selector: &resourcepb.Subject_Identity{Identity: &resourcepb.IdentityRef{Uid: identity.UID}}}, PolicySetRefs: []*resourcepb.SetReference{{Uid: setUID}}}})
	selector := &resourcepb.EnvironmentSelector{Environment: &resourcepb.EnvironmentTarget{Name: environment.Name, Uid: string(environment.UID)}}
	grant := func(op resourcepb.EnvironmentAccess_Operation) {
		rules.PutPolicySet(&policypb.PolicySet{Identity: &policypb.PolicyResourceIdentity{Name: "test-read", Uid: setUID}, Spec: &resourcepb.PolicySetSpec{Grants: []*resourcepb.Grant{{Permission: &resourcepb.Grant_Environment{Environment: &resourcepb.EnvironmentAccess{Operations: []resourcepb.EnvironmentAccess_Operation{op}, Environments: []*resourcepb.EnvironmentSelector{selector}}}}}}})
	}
	grant(resourcepb.EnvironmentAccess_OPERATION_RESUME)
	check(false)
	grant(resourcepb.EnvironmentAccess_OPERATION_READ)
	check(true)
	if _, err := rpc.ResumeEnvironment(ctx, &environmentpb.ResumeEnvironmentRequest{EnvironmentUid: target.GetUid(), ResumeToken: lifecycle.NewResumeToken(target, environment.Spec.WakeGeneration)}); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("read-only resume: %v", err)
	}
	policyError = errors.New("watch unavailable")
	check(false)
	policyError = nil
	selector.Environment = &resourcepb.EnvironmentTarget{Name: environment.Name, Uid: "another-uid"}
	grant(resourcepb.EnvironmentAccess_OPERATION_READ)
	check(false)
	selector = &resourcepb.EnvironmentSelector{BoundIdentity: &resourcepb.BoundIdentitySelector{Name: worker.Name, Uid: identity.UID}}
	grant(resourcepb.EnvironmentAccess_OPERATION_READ)
	check(false)
	selector.BoundIdentity = &resourcepb.BoundIdentitySelector{Name: worker.Name, Uid: worker.UID}
	grant(resourcepb.EnvironmentAccess_OPERATION_READ)
	check(true)
	rules.DeleteBinding("test-binding")
	check(false)
}

// Suspend and the two settings each follow their own grant.
func TestDelegatedEnvironmentControlFollowsGrants(t *testing.T) {
	environment := environmentObject(environmentUID)
	objects := readerWithEnvironments(t, environment)
	policy := newPolicy(t)
	worker := policy.CreateIdentityAndWait(t, "test-worker")
	identity := policy.CreateIdentityAndWait(t, "test-parent")
	environment.Spec.Identity = &environmentapi.IdentityRef{UID: worker.UID}
	objects.record(t, environment)
	rules := access.NewIndex()
	rules.PutIdentity(identity.UID)
	var policyError error
	manager, err := resume.NewManager(lifecycle.Options{
		Namespace: discoveryNamespace, Objects: objects.objects, Records: objects.records(), Identities: policy.View(),
		EnvironmentRules: rules, PolicyReady: func() error { return policyError },
	})
	if err != nil {
		t.Fatal(err)
	}
	rpc := serveIdentityDiscoveryWithLifecycle(t, policy, objects, runtimeconfig.Catalog{}, nil, manager)
	ctx := delegatedServiceContext(t, peertls.ActionsURI, identity)
	suspend := &environmentpb.SuspendEnvironmentRequest{EnvironmentUid: environmentUID}
	wake := &environmentpb.SetEnvironmentWakeOnSendRequest{EnvironmentUid: environmentUID, WakeOnSend: true}
	idle := &environmentpb.SetEnvironmentIdleSuspendRequest{EnvironmentUid: environmentUID, IdleSuspendAfter: durationpb.New(2 * time.Minute)}
	expect := func(suspendWant, settingsWant codes.Code) {
		t.Helper()
		_, suspendErr := rpc.SuspendEnvironment(ctx, suspend)
		_, wakeErr := rpc.SetEnvironmentWakeOnSend(ctx, wake)
		_, idleErr := rpc.SetEnvironmentIdleSuspend(ctx, idle)
		if status.Code(suspendErr) != suspendWant || status.Code(wakeErr) != settingsWant || status.Code(idleErr) != settingsWant {
			t.Fatalf("suspend, wake-on-send and idle suspend = %v, %v, %v; want %v, %v, %v", suspendErr, wakeErr, idleErr, suspendWant, settingsWant, settingsWant)
		}
	}
	expect(codes.NotFound, codes.NotFound)
	const setUID = "00000000-0000-4000-8000-00000000000d"
	rules.PutBinding(&policypb.PolicyBinding{Identity: &policypb.PolicyResourceIdentity{Name: "test-binding"}, Spec: &resourcepb.PolicyBindingSpec{Subject: &resourcepb.Subject{Selector: &resourcepb.Subject_Identity{Identity: &resourcepb.IdentityRef{Uid: identity.UID}}}, PolicySetRefs: []*resourcepb.SetReference{{Uid: setUID}}}})
	grant := func(ops ...resourcepb.EnvironmentAccess_Operation) {
		selector := &resourcepb.EnvironmentSelector{Environment: &resourcepb.EnvironmentTarget{Name: environment.Name, Uid: environmentUID}}
		rules.PutPolicySet(&policypb.PolicySet{Identity: &policypb.PolicyResourceIdentity{Name: "test-environment-control", Uid: setUID}, Spec: &resourcepb.PolicySetSpec{Grants: []*resourcepb.Grant{{Permission: &resourcepb.Grant_Environment{Environment: &resourcepb.EnvironmentAccess{Operations: ops, Environments: []*resourcepb.EnvironmentSelector{selector}}}}}}})
	}
	grant(resourcepb.EnvironmentAccess_OPERATION_RESUME)
	expect(codes.NotFound, codes.NotFound)
	grant(resourcepb.EnvironmentAccess_OPERATION_READ)
	expect(codes.PermissionDenied, codes.PermissionDenied)
	grant(resourcepb.EnvironmentAccess_OPERATION_SUSPEND, resourcepb.EnvironmentAccess_OPERATION_CONFIGURE)
	policyError = errors.New("test policy watch unavailable")
	expect(codes.Unavailable, codes.Unavailable)
	policyError = nil
	grant(resourcepb.EnvironmentAccess_OPERATION_READ, resourcepb.EnvironmentAccess_OPERATION_CONFIGURE)
	expect(codes.PermissionDenied, codes.OK)
	grant(resourcepb.EnvironmentAccess_OPERATION_READ, resourcepb.EnvironmentAccess_OPERATION_SUSPEND)
	expect(codes.OK, codes.PermissionDenied)
	stored := objects.environment(t, environment.Name)
	if stored.Spec.Running || !stored.Spec.WakeOnSend || stored.Spec.IdleSuspendAfter == nil || stored.Spec.IdleSuspendAfter.Duration != 2*time.Minute {
		t.Fatalf("granted changes stored as %+v", stored.Spec)
	}
}
