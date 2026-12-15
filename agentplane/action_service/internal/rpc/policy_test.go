package rpc

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"

	"github.com/agentydragon/ducktape/agentplane/action_service/api/contracts/action_servicepb"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/admission/catalog"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/admission/policies"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/store"
	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	policyapi "github.com/agentydragon/ducktape/agentplane/policy/api/v1alpha1"
	"github.com/agentydragon/ducktape/agentplane/policy/reader"
	"github.com/agentydragon/ducktape/agentplane/testing/eventually"
	"github.com/agentydragon/ducktape/agentplane/testing/grpcstream"
	"github.com/google/uuid"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/util/wait"
)

func TestWatchActionPolicyFollowsPolicyAndHealth(t *testing.T) {
	namespace := newPolicyNamespace(t)
	set := namespace.policySet(t, "watched-set", exactActions(testGroup, testAction))
	index := namespace.watch(t)
	s := serveWithPolicy(t, &catalog.Catalog{}, namespace, index)
	request := &action_servicepb.GetActionPolicyRequest{Subject: accountView(callerAccount)}
	stream, err := s.client.WatchActionPolicy(as(t, s.operatorToken), request)
	if err != nil {
		t.Fatal(err)
	}
	until := func(what string, accept func(*action_servicepb.CallerActionPolicy) bool) *action_servicepb.CallerActionPolicy {
		t.Helper()
		for {
			frame, err := stream.Recv()
			if err != nil {
				t.Fatalf("waiting for %s: %v", what, err)
			}
			if policy := frame.GetActionPolicy(); accept(policy) {
				return policy
			}
		}
	}
	initial := until("initial snapshot", func(policy *action_servicepb.CallerActionPolicy) bool { return policy.GetSynced() })
	if !proto.Equal(initial.GetSubject(), request.Subject) || len(initial.GetBindings()) != 0 {
		t.Fatalf("initial policy = %v", initial)
	}
	binding := namespace.binding(t, "watched-binding", callerAccount, set.Name)
	until("binding and its policy", func(policy *action_servicepb.CallerActionPolicy) bool {
		return policy.GetSynced() && len(policy.GetBindings()) == 1 && len(policy.GetAutoApproveIf()) == 1
	})
	set.Spec.Rules = []policyapi.Rule{exactActions(testGroup, "test-other-action")}
	namespace.identities.UpdateDatabasePolicySet(t, set)
	until("updated PolicySet", func(policy *action_servicepb.CallerActionPolicy) bool {
		actions := policy.GetAutoApprovalCandidates()
		return len(actions) == 1 && actions[0].GetName() == "test-other-action"
	})
	namespace.identities.DeleteDatabasePolicyBinding(t, binding.Name)
	until("binding removal", func(policy *action_servicepb.CallerActionPolicy) bool {
		return policy.GetSynced() && len(policy.GetBindings()) == 0
	})
	index.Health.RecordFailure(reader.PolicyBindings, errors.New("test watch failed"))
	until("unavailable index", func(policy *action_servicepb.CallerActionPolicy) bool { return !policy.GetSynced() })
	index.Health.RecordSuccess(reader.PolicyBindings)
	until("recovered index", func(policy *action_servicepb.CallerActionPolicy) bool { return policy.GetSynced() })
}

func TestWatchActionPolicyUsesGetAuthorizationAndHTTPFacade(t *testing.T) {
	namespace := newPolicyNamespace(t)
	namespace.policySet(t, "watched-set", exactActions(testGroup, testAction))
	namespace.binding(t, "watched-binding", callerAccount, "watched-set")
	index := namespace.watch(t)
	s := serveWithPolicy(t, &catalog.Catalog{}, namespace, index)
	eventually.Eventually(t, "the operator's binding diagnostics", func() bool {
		view, err := s.readPolicy(t, s.operatorToken, accountView(callerAccount))
		return err == nil && len(view.GetBindings()) == 1 && view.GetBindings()[0].GetReady() != nil
	})
	for name, tc := range map[string]struct {
		token   string
		subject *identitypb.ServiceAccount
	}{
		"workload": {callerCertificate, nil},
		"operator": {s.operatorToken, accountView(callerAccount)},
	} {
		t.Run(name, func(t *testing.T) {
			request := &action_servicepb.GetActionPolicyRequest{Subject: tc.subject}
			want, err := s.client.GetActionPolicy(as(t, tc.token), request)
			if err != nil {
				t.Fatal(err)
			}
			stream, err := s.client.WatchActionPolicy(as(t, tc.token), request)
			if err != nil {
				t.Fatal(err)
			}
			got, err := stream.Recv()
			if err != nil || !proto.Equal(got, want) {
				t.Fatalf("watch = %v, %v; get = %v", got, err, want)
			}
		})
	}
	invalid, err := s.client.WatchActionPolicy(as(t, s.operatorToken), &action_servicepb.GetActionPolicyRequest{})
	if err != nil {
		t.Fatal(err)
	}
	_, err = invalid.Recv()
	wantCode(t, "operator without a subject", err, codes.InvalidArgument)

	call, err := http.NewRequestWithContext(as(t, s.operatorToken), http.MethodGet,
		s.url+"/v1/action-policy:watch?subject.namespace="+callerAccount.Namespace+"&subject.name="+callerAccount.Name, nil)
	if err != nil {
		t.Fatal(err)
	}
	call.Header.Set("Authorization", "Bearer "+s.operatorToken)
	response, err := http.DefaultClient.Do(call)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	frame := &action_servicepb.GetActionPolicyResponse{}
	grpcstream.Gateway(t, response).Read(frame)
	if !proto.Equal(frame.GetActionPolicy().GetSubject(), accountView(callerAccount)) {
		t.Fatalf("HTTP watch = %v", frame)
	}
}

func TestIdentityActionPolicyUsesTheSameAuthorizationAndRedaction(t *testing.T) {
	s := serve(t)
	identity := s.otherCaller.Identity.Proto()
	request := &action_servicepb.GetActionPolicyRequest{IdentitySelector: &identitypb.IdentitySelector{Uid: identity.Uid}}
	for _, tc := range []struct {
		name, token string
		operator    bool
		code        codes.Code
	}{
		{name: "workload reading another Identity", token: callerCertificate},
		{name: "operator", token: s.operatorToken, operator: true},
		{name: "service reader", token: readerCertificate, code: codes.PermissionDenied},
		{name: "Kubernetes bearer", token: validKubernetesToken, code: codes.Unauthenticated},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := as(t, tc.token)
			want, getErr := s.client.GetActionPolicy(ctx, request)
			watch, err := s.client.WatchActionPolicy(ctx, request)
			if err != nil {
				t.Fatal(err)
			}
			got, watchErr := watch.Recv()
			wantCode(t, "get", getErr, tc.code)
			wantCode(t, "watch", watchErr, tc.code)
			if tc.code != codes.OK || getErr != nil || watchErr != nil {
				return
			}
			if !proto.Equal(got, want) {
				t.Fatalf("watch = %v, get = %v", got, want)
			}
			policy := got.GetActionPolicy()
			if !policy.GetSynced() || !proto.Equal(policy.GetIdentity(), identity) || policy.GetSubject() != nil ||
				!slices.Equal(bindingNames(policy), []string{"admit-" + identity.GetName()}) || len(policy.GetAutoApproveIf()) != 1 {
				t.Fatalf("Identity policy = %v", policy)
			}
			binding := policy.GetBindings()[0]
			if (binding.Ready != nil) != tc.operator || (binding.Generation != nil) != tc.operator {
				t.Fatalf("binding diagnostics for %s = %v", tc.name, binding)
			}
		})
	}
	own, err := s.client.GetActionPolicy(as(t, otherCertificate), &action_servicepb.GetActionPolicyRequest{})
	named, namedErr := s.client.GetActionPolicy(as(t, otherCertificate), request)
	if err != nil || namedErr != nil || !proto.Equal(own, named) {
		t.Fatalf("implicit self = %v, %v; explicit self = %v, %v", own, err, named, namedErr)
	}
}

func TestIdentityPolicyWatchStaysWithTheSelectedUID(t *testing.T) {
	namespace := newPolicyNamespace(t)
	set := namespace.policySet(t, "watched-set", exactActions(testGroup, testAction))
	// The ServiceAccount shares the Identity's name and has a live policy.
	account := auth.Account{Namespace: testNamespace, Name: "watched-identity"}
	namespace.binding(t, "account-binding", account, set.Name)
	identity := namespace.identities.CreateIdentityAndWait(t, account.Name)
	namespace.identities.GrantIdentityPolicy(t, identity, set.Name)
	index := namespace.watch(t)
	s := serveWithPolicy(t, &catalog.Catalog{}, namespace, index)
	request := &action_servicepb.GetActionPolicyRequest{Identity: &identitypb.Identity{Uid: identity.UID}}
	ctx := as(t, s.operatorToken)
	watch, err := s.client.WatchActionPolicy(ctx, request)
	if err != nil {
		t.Fatal(err)
	}
	initial, err := watch.Recv()
	if err != nil || len(initial.GetActionPolicy().GetAutoApproveIf()) != 1 ||
		!proto.Equal(initial.GetActionPolicy().GetIdentity(), &identitypb.Identity{Name: identity.Name, Uid: identity.UID}) {
		t.Fatalf("initial Identity policy = %v, %v", initial, err)
	}

	successor := namespace.identities.ReplaceIdentityAndWait(t, identity)
	namespace.identities.GrantIdentityPolicy(t, successor, set.Name)
	successorRequest := &action_servicepb.GetActionPolicyRequest{Identity: &identitypb.Identity{Name: successor.Name, Uid: successor.UID}}
	eventually.Eventually(t, "the successor's policy", func() bool {
		got, err := s.client.GetActionPolicy(ctx, successorRequest)
		return err == nil && proto.Equal(got.GetActionPolicy().GetIdentity(), successorRequest.Identity) &&
			len(got.GetActionPolicy().GetAutoApproveIf()) != 0
	})
	cleared, err := watch.Recv()
	empty := &action_servicepb.GetActionPolicyResponse{ActionPolicy: &action_servicepb.CallerActionPolicy{
		Identity: request.Identity, Synced: true,
	}}
	// Binding deletion may arrive before the Identity deletion, while the
	// display name is still available. Both frames must clear the grants.
	if err != nil || (!proto.Equal(cleared, empty) && !proto.Equal(cleared, &action_servicepb.GetActionPolicyResponse{
		ActionPolicy: &action_servicepb.CallerActionPolicy{Identity: initial.GetActionPolicy().GetIdentity(), Synced: true},
	})) {
		t.Fatalf("watch after replacement = %v, %v; want %v", cleared, err, empty)
	}
	got, err := s.client.GetActionPolicy(ctx, request)
	if err != nil || !proto.Equal(got, empty) {
		t.Fatalf("get after replacement = %v, %v; want %v", got, err, empty)
	}
}

func TestIdleActionPolicyWatchEndsWhenCredentialIsRevoked(t *testing.T) {
	s := serve(t)
	stream, err := s.client.WatchActionPolicy(as(t, callerCertificate), &action_servicepb.GetActionPolicyRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := stream.Recv(); err != nil {
		t.Fatal(err)
	}
	s.revokeCertificate(t, callerCertificate)
	_, err = stream.Recv()
	wantCode(t, "revoked policy watch", err, codes.Unauthenticated)
}

// unboundAccount is an account no binding names.
var unboundAccount = auth.Account{Namespace: "test-elsewhere", Name: "test-unbound"}

func (n policyNamespace) policySet(t *testing.T, name string, rules ...policyapi.Rule) *policyapi.PolicySet {
	t.Helper()
	set := &policyapi.PolicySet{
		ObjectMeta: metav1.ObjectMeta{Namespace: n.name, Name: name}, Spec: policyapi.PolicySetSpec{Rules: rules},
	}
	n.identities.SeedPolicies(t, set)
	return n.identities.DatabasePolicySet(t, name)
}

func (n policyNamespace) binding(t *testing.T, name string, subject auth.Account, sets ...string) *policyapi.PolicyBinding {
	t.Helper()
	binding := &policyapi.PolicyBinding{
		ObjectMeta: metav1.ObjectMeta{Namespace: n.name, Name: name},
		Spec: policyapi.PolicyBindingSpec{
			Subject: policyapi.Subject{Namespace: subject.Namespace, Name: subject.Name}, PolicySetRefs: policyapi.RequestedSets(sets),
		},
	}
	n.identities.SeedPolicies(t, binding)
	return n.identities.DatabasePolicyBinding(t, name)
}

const (
	testGroup  = "test-group"
	testAction = "test-action"
)

// refusedSchema is an argument_schema rule the CRD admits and this service refuses: its schema is no JSON Schema.
func refusedSchema() policyapi.Rule {
	return policyapi.Rule{Type: policies.RuleType, Policy: &policyapi.ActionPolicy{
		Type:    string(store.PolicyArgumentSchema),
		Actions: map[string]policyapi.ActionNames{testGroup: {testAction}},
		Schema:  &runtime.RawExtension{Raw: []byte(`{"type": 5}`)},
	}}
}

// accountView is the account as a request or a view names it.
func accountView(account auth.Account) *identitypb.ServiceAccount {
	return store.ServiceAccount(account).Proto()
}

// readPolicy is the policy the bearer is shown of the subject, its own when subject is nil.
func (s *served) readPolicy(t *testing.T, token string, subject *identitypb.ServiceAccount) (*action_servicepb.CallerActionPolicy, error) {
	t.Helper()
	got, err := s.client.GetActionPolicy(as(t, token), &action_servicepb.GetActionPolicyRequest{Subject: subject})
	return got.GetActionPolicy(), err
}

// bindingNames are the view's bindings by name.
func bindingNames(view *action_servicepb.CallerActionPolicy) []string {
	var names []string
	for _, binding := range view.GetBindings() {
		names = append(names, binding.GetName())
	}
	return names
}

func TestEachPrincipalReadsThePolicyOfTheAccountsItMayName(t *testing.T) {
	namespace := newPolicyNamespace(t)
	namespace.policySet(t, "test-set", exactActions(testGroup, testAction))
	for binding, account := range map[string]auth.Account{
		"test-caller-binding": callerAccount, "test-other-binding": otherAccount,
	} {
		namespace.binding(t, binding, account, "test-set")
	}
	index := namespace.watch(t)
	s := serveWithPolicy(t, &catalog.Catalog{}, namespace, index)
	for name, tc := range map[string]struct {
		token string
		// subject is the account named, or nil for the caller's own.
		subject *auth.Account
		code    codes.Code
		// whose policy is shown, by account and its bindings, and whether with the operator's diagnostics.
		whose    auth.Account
		bindings []string
		operator bool
	}{
		"its own, named by a caller":           {token: callerCertificate, subject: &callerAccount, whose: callerAccount, bindings: []string{"test-caller-binding"}},
		"another account's, by a caller":       {token: callerCertificate, subject: &otherAccount, whose: otherAccount, bindings: []string{"test-other-binding"}},
		"an account no binding names":          {token: callerCertificate, subject: &unboundAccount, whose: unboundAccount},
		"a service reader has no policy grant": {token: secondReaderCertificate, code: codes.PermissionDenied},
		"another account's, by a service reader": {
			token: secondReaderCertificate, subject: &callerAccount, code: codes.PermissionDenied,
		},
		"an account's, by an operator": {
			token: s.operatorToken, subject: &callerAccount, whose: callerAccount, bindings: []string{"test-caller-binding"}, operator: true,
		},
		"another service reader's own":                 {token: readerCertificate, code: codes.PermissionDenied},
		"another account's, by another service reader": {token: readerCertificate, subject: &callerAccount, code: codes.PermissionDenied},
		"a Kubernetes bearer's own":                    {token: validKubernetesToken, code: codes.Unauthenticated},
		"another account's, by a Kubernetes bearer":    {token: validKubernetesToken, subject: &callerAccount, code: codes.Unauthenticated},
		"an operator's own, which it has none of":      {token: s.operatorToken, code: codes.InvalidArgument},
	} {
		var subject *identitypb.ServiceAccount
		if tc.subject != nil {
			subject = accountView(*tc.subject)
		}
		got, err := s.readPolicy(t, tc.token, subject)
		if tc.code != codes.OK {
			wantCode(t, name, err, tc.code)
			continue
		}
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		if !proto.Equal(got.GetSubject(), accountView(tc.whose)) || !got.GetSynced() || !slices.Equal(bindingNames(got), tc.bindings) {
			t.Errorf("%s: shown %v, want the policy of %v with bindings %v", name, got, tc.whose, tc.bindings)
		}
		for _, binding := range got.GetBindings() {
			if (binding.Generation != nil) != tc.operator {
				t.Errorf("%s: binding %v, want the operator's diagnostics only for an operator", name, binding)
			}
		}
	}
}

func TestActionPolicyRejectsMalformedSelectors(t *testing.T) {
	s := serve(t)
	for name, request := range map[string]*action_servicepb.GetActionPolicyRequest{
		"mixed Identity forms":          {Identity: s.caller.Identity.Proto(), IdentitySelector: &identitypb.IdentitySelector{Uid: s.caller.Identity.UID}},
		"empty UID selector":            {IdentitySelector: &identitypb.IdentitySelector{}},
		"both selectors":                {Subject: accountView(callerAccount), Identity: s.caller.Identity.Proto()},
		"no namespace":                  {Subject: &identitypb.ServiceAccount{Name: callerAccount.Name}},
		"no ServiceAccount name":        {Subject: &identitypb.ServiceAccount{Namespace: testNamespace}},
		"malformed namespace":           {Subject: &identitypb.ServiceAccount{Namespace: "bad.namespace", Name: callerAccount.Name}},
		"malformed ServiceAccount name": {Subject: &identitypb.ServiceAccount{Namespace: testNamespace, Name: "bad/account"}},
		"empty ServiceAccount":          {Subject: &identitypb.ServiceAccount{}},
		"no Identity UID":               {Identity: &identitypb.Identity{Name: s.caller.Identity.Name}},
		"malformed Identity name":       {Identity: &identitypb.Identity{Name: "bad/name", Uid: s.caller.Identity.UID}},
		"malformed Identity UID":        {Identity: &identitypb.Identity{Name: s.caller.Identity.Name, Uid: "not-a-uid"}},
		"zero Identity UID":             {Identity: &identitypb.Identity{Name: s.caller.Identity.Name, Uid: uuid.Nil.String()}},
		"empty Identity":                {Identity: &identitypb.Identity{}},
	} {
		t.Run(name, func(t *testing.T) {
			for _, token := range []string{callerCertificate, s.operatorToken} {
				ctx := as(t, token)
				_, err := s.client.GetActionPolicy(ctx, request)
				wantCode(t, "get", err, codes.InvalidArgument)
				watch, err := s.client.WatchActionPolicy(ctx, request)
				if err != nil {
					t.Fatal(err)
				}
				_, err = watch.Recv()
				wantCode(t, "watch", err, codes.InvalidArgument)
			}
		})
	}
}

func TestOnlyAnOperatorIsShownTheBindingDiagnostics(t *testing.T) {
	namespace := newPolicyNamespace(t)
	set := namespace.policySet(t, "test-set", exactActions(testGroup, testAction))
	refused := namespace.policySet(t, "test-refused-set", refusedSchema())
	binding := &policyapi.PolicyBinding{
		ObjectMeta: metav1.ObjectMeta{Namespace: namespace.name, Name: "test-binding"},
		Spec: policyapi.PolicyBindingSpec{
			Subject:       policyapi.Subject{Namespace: callerAccount.Namespace, Name: callerAccount.Name},
			PolicySetRefs: policyapi.RequestedSets([]string{"test-set", "test-refused-set", "test-missing-set"}),
		},
	}
	namespace.identities.SeedPolicies(t, binding)
	binding = namespace.identities.DatabasePolicyBinding(t, binding.Name)
	index := namespace.watch(t)
	s := serveWithPolicy(t, &catalog.Catalog{}, namespace, index)
	workloadView := &action_servicepb.CallerActionPolicy{
		Subject: accountView(callerAccount), Synced: true,
		Bindings: []*action_servicepb.CallerBinding{{
			Name: "test-binding", PolicySets: []*action_servicepb.ActionPolicySet{{Name: "test-set", Generation: set.Generation}},
		}},
		AutoApproveIf: []*action_servicepb.EffectivePolicy{{
			Binding: "test-binding", PolicySet: "test-set", Source: action_servicepb.PolicySource_POLICY_SOURCE_RULES, Index: 0,
			Policy: &action_servicepb.Policy{Kind: &action_servicepb.Policy_ExactActions{ExactActions: &action_servicepb.ExactActionsPolicy{
				Actions: []*action_servicepb.GroupActions{{Group: testGroup, Names: []string{testAction}}},
			}}},
		}},
		AutoApprovalCandidates: []*action_servicepb.AutoApprovalCandidate{{Group: testGroup, Name: testAction}},
	}
	operatorView := proto.CloneOf(workloadView)
	operatorView.Bindings[0] = &action_servicepb.CallerBinding{
		Name: "test-binding",
		PolicySets: []*action_servicepb.ActionPolicySet{
			{Name: "test-set", Generation: set.Generation},
			// A refusal's reason is its parser's own text: only that the set is refused is compared.
			{Name: "test-refused-set", Generation: refused.Generation, Refused: proto.String("")},
		},
		MissingPolicySets: []string{"test-missing-set"},
		Generation:        &binding.Generation,
	}
	subject := accountView(callerAccount)
	for name, tc := range map[string]struct {
		token   string
		subject *identitypb.ServiceAccount
		want    *action_servicepb.CallerActionPolicy
	}{
		"a workload naming the subject":     {callerCertificate, subject, workloadView},
		"another caller naming the subject": {otherCertificate, subject, workloadView},

		"an operator naming the subject": {s.operatorToken, subject, operatorView},
	} {
		// The view follows the same current resolution that admission uses; persisted status is not part of it.
		var got *action_servicepb.CallerActionPolicy
		err := wait.PollUntilContextTimeout(t.Context(), 20*time.Millisecond, callDeadline, true, func(context.Context) (bool, error) {
			var err error
			got, err = s.readPolicy(t, tc.token, tc.subject)
			for _, binding := range got.GetBindings() {
				for _, set := range binding.GetPolicySets() {
					if set.Refused != nil {
						set.Refused = proto.String("")
					}
				}
			}
			if name == "an operator naming the subject" {
				if len(got.GetBindings()) != 1 {
					return false, err
				}
				ready := got.GetBindings()[0].GetReady()
				if ready == nil || ready.GetStatus() != action_servicepb.ConditionStatus_CONDITION_STATUS_FALSE ||
					ready.GetReason() != policyapi.PolicySetUnavailable ||
					ready.GetObservedGeneration() != binding.Generation ||
					!strings.Contains(ready.GetMessage(), "test-missing-set") ||
					!strings.Contains(ready.GetMessage(), "test-refused-set") {
					return false, err
				}
			}
			for _, view := range []*action_servicepb.CallerActionPolicy{got, tc.want} {
				for _, binding := range view.GetBindings() {
					binding.Ready = nil
				}
			}
			return proto.Equal(got, tc.want), err
		})
		if err != nil {
			t.Errorf("%s is shown\n%s\nwant\n%s\n%v", name, protojson.Format(got), protojson.Format(tc.want), err)
		}
	}
}

func TestAPolicyIndexWhoseWatchFailsShowsNothingAutoDecided(t *testing.T) {
	namespace := newPolicyNamespace(t)
	namespace.policySet(t, "test-set", exactActions(testGroup, testAction))
	namespace.binding(t, "test-binding", callerAccount, "test-set")
	index := namespace.watch(t)
	s := serveWithPolicy(t, &catalog.Catalog{}, namespace, index)
	if got, err := s.readPolicy(t, callerCertificate, accountView(callerAccount)); err != nil || !got.GetSynced() || len(got.GetAutoApproveIf()) != 1 {
		t.Fatalf("the caller's policy while the index is available: %v, %v", got, err)
	}

	index.Health.RecordFailure(reader.PolicyBindings, errors.New("test: the watch failed"))
	// The binding and its set remain, but the workload is refused until the index recovers, as Unavailable so that it
	// retries, and the operator sees unsynced policy.
	_, err := s.readPolicy(t, callerCertificate, nil)
	wantCode(t, "unavailable Identity binding index", err, codes.Unavailable)
	unsynced := &action_servicepb.CallerActionPolicy{Subject: accountView(callerAccount)}
	for name, tc := range map[string]struct {
		token   string
		subject *identitypb.ServiceAccount
	}{
		"the caller's, to an operator": {s.operatorToken, accountView(callerAccount)},
	} {
		if got, err := s.readPolicy(t, tc.token, tc.subject); err != nil || !proto.Equal(got, unsynced) {
			t.Errorf("%s: %v, %v; want %v", name, got, err, unsynced)
		}
	}
}

func TestTheHTTPFacadeAnswersActionPolicyAsTheRPC(t *testing.T) {
	namespace := newPolicyNamespace(t)
	namespace.policySet(t, "test-set", exactActions(testGroup, testAction))
	namespace.binding(t, "test-caller-binding", callerAccount, "test-set")
	namespace.binding(t, "test-other-binding", otherAccount, "test-set")
	index := namespace.watch(t)
	s := serveWithPolicy(t, &catalog.Catalog{}, namespace, index)
	account := fmt.Sprintf("?subject.namespace=%s&subject.name=%s", otherAccount.Namespace, otherAccount.Name)
	identity := s.otherCaller.Identity.Proto()
	named := "?" + url.Values{"identity.uid": {identity.GetUid()}}.Encode()
	for name, tc := range map[string]struct {
		token, query string
		request      *action_servicepb.GetActionPolicyRequest
	}{
		"a caller's own":                 {callerCertificate, "", &action_servicepb.GetActionPolicyRequest{}},
		"another account's, by a caller": {callerCertificate, account, &action_servicepb.GetActionPolicyRequest{Subject: accountView(otherAccount)}},
		"an account's, by an operator":   {s.operatorToken, account, &action_servicepb.GetActionPolicyRequest{Subject: accountView(otherAccount)}},
		"direct UID":                     {s.operatorToken, "?identityUid=" + identity.GetUid(), &action_servicepb.GetActionPolicyRequest{IdentityUid: proto.String(identity.Uid)}},
		"an Identity's, by an operator":  {s.operatorToken, named, &action_servicepb.GetActionPolicyRequest{IdentitySelector: &identitypb.IdentitySelector{Uid: identity.Uid}}},
	} {
		code, body := s.get(t, "/v1/action-policy"+tc.query, tc.token)
		answered := &action_servicepb.GetActionPolicyResponse{}
		if code != http.StatusOK || protojson.Unmarshal(body, answered) != nil {
			t.Errorf("%s: %d %s", name, code, body)
			continue
		}
		rpc, err := s.client.GetActionPolicy(as(t, tc.token), tc.request)
		if err != nil || !proto.Equal(answered, rpc) || len(rpc.GetActionPolicy().GetBindings()) != 1 {
			t.Errorf("%s: the HTTP answer %v differs from the RPC's %v, %v", name, answered, rpc, err)
		}
	}
	for name, tc := range map[string]struct {
		token, query string
		code         int
	}{
		"no bearer":                     {"", "", http.StatusUnauthorized},
		"an unlabeled reader":           {readerCertificate, "", http.StatusForbidden},
		"an operator naming no account": {s.operatorToken, "", http.StatusBadRequest},
		"a subject without a name":      {callerCertificate, "?subject.namespace=" + testNamespace, http.StatusBadRequest},
		"an Identity without a UID":     {callerCertificate, "?identity.name=" + identity.GetName(), http.StatusBadRequest},
		"mixed UID forms":               {callerCertificate, "?identityUid=" + identity.GetUid() + "&identitySelector.uid=" + identity.GetUid(), http.StatusBadRequest},
		"mixed Identity forms":          {callerCertificate, named + "&identitySelector.uid=" + identity.GetUid(), http.StatusBadRequest},
		"both selectors":                {callerCertificate, account + "&" + strings.TrimPrefix(named, "?"), http.StatusBadRequest},
	} {
		if code, body := s.get(t, "/v1/action-policy"+tc.query, tc.token); code != tc.code {
			t.Errorf("%s: %d %s, want %d", name, code, body, tc.code)
		}
	}
}
