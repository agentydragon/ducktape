package service

import (
	"errors"
	"testing"

	"github.com/agentydragon/ducktape/agentplane/environments/access"
	"github.com/agentydragon/ducktape/agentplane/environments/internal/resume"
	"github.com/agentydragon/ducktape/agentplane/environments/lifecycle"
	environmentpb "github.com/agentydragon/ducktape/agentplane/environments/v1"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	policyapi "github.com/agentydragon/ducktape/agentplane/policy/api/v1alpha1"
	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"
	sandboxapi "github.com/agentydragon/ducktape/agentplane/sandboxes/api"
	"github.com/agentydragon/ducktape/agentplane/sandboxes/runtimeconfig"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
)

func TestIdentityResumeProjectionAndDelegatedAdmissionFollowCurrentGrant(t *testing.T) {
	sandbox := sandboxObject(sandboxUID)
	sandbox.Spec.Identity = &sandboxapi.IdentityRef{Name: "test-agent"}
	objects := readerWithObjects(t, sandbox)
	policy := newPolicy(t)
	identity := policy.CreateIdentityAndWait(t, "test-agent")
	sandbox.Spec.Identity.UID = identity.UID
	objects.record(t, sandbox)
	rules := access.NewIndex()
	rules.PutIdentity(identity)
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
	target := &identitypb.EnvironmentTarget{Namespace: sandbox.Namespace, Name: sandbox.Name, Uid: string(sandbox.UID)}
	get := &environmentpb.GetEnvironmentRequest{Target: target}
	view, err := rpc.GetEnvironment(ctx, get)
	if err != nil || view.GetActions().GetResumeEligibility() != nil || view.GetActions().GetResumeToken() != "" {
		t.Fatalf("ungranted projection = %v, %v", view, err)
	}
	token := lifecycle.NewResumeToken(target, sandbox.Spec.WakeGeneration)
	request := &environmentpb.ResumeEnvironmentRequest{Target: target, ResumeToken: token}
	if _, err := rpc.ResumeEnvironment(ctx, request); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("ungranted own resume = %v", err)
	}
	const policySetUID = "00000000-0000-4000-8000-00000000000d"
	rules.PutPolicySet(&policyapi.PolicySet{ObjectMeta: metav1.ObjectMeta{Name: "test-resume", UID: types.UID(policySetUID)}, Spec: policyapi.PolicySetSpec{Rules: []policyapi.Rule{{Type: "environment", Operations: []string{"resume"}, Environments: []policyapi.EnvironmentSelector{{BoundIdentity: &policyapi.BoundIdentitySelector{Self: true}}}}}}})
	rules.PutBinding(&policyapi.PolicyBinding{ObjectMeta: metav1.ObjectMeta{Name: "test-binding"}, Spec: policyapi.PolicyBindingSpec{Subject: policyapi.Subject{Identity: &policyapi.IdentityRef{Name: identity.Name, UID: identity.UID}}, PolicySets: []string{"test-resume"}, PolicySetUIDs: map[string]string{"test-resume": policySetUID}}})
	view, err = rpc.GetEnvironment(ctx, get)
	if err != nil || view.GetActions().GetResumeToken() != token || view.GetActions().GetWakeGeneration() != sandbox.Spec.WakeGeneration {
		t.Fatalf("granted projection = %v, %v", view, err)
	}
	if _, err := rpc.ResumeEnvironment(ctx, request); err != nil {
		t.Fatalf("granted delegated resume = %v", err)
	}
	rules.DeleteBinding("test-binding")
	view, err = rpc.GetEnvironment(ctx, get)
	if err != nil || view.GetActions().GetResumeToken() != "" || view.GetActions().GetResumeEligibility() != nil {
		t.Fatalf("revoked projection = %v, %v", view, err)
	}
	if _, err := rpc.ResumeEnvironment(ctx, request); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("revoked resume = %v", err)
	}
	policyError = errors.New("test policy watch unavailable")
	view, err = rpc.GetEnvironment(ctx, get)
	if err != nil || view.GetActions().GetResumeToken() != "" {
		t.Fatalf("self-read during policy failure = %v, %v", view, err)
	}
	if _, err := rpc.ResumeEnvironment(ctx, request); status.Code(err) != codes.Unavailable {
		t.Fatalf("resume during policy failure = %v", err)
	}
}
