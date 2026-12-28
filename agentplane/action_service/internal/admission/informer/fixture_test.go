package informer

import (
	"context"
	"fmt"
	"os"
	"sync/atomic"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/testing/eventually"

	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	"github.com/agentydragon/ducktape/agentplane/policy/api/policypb"
	resourcepb "github.com/agentydragon/ducktape/agentplane/policy/api/resourcev1"
	"github.com/agentydragon/ducktape/agentplane/policy/client/reader"
	policyservicetesting "github.com/agentydragon/ducktape/agentplane/policy/testing/policyservice"
	"github.com/agentydragon/ducktape/agentplane/policy/testing/policyspec"
	"google.golang.org/protobuf/proto"
)

var fixtures atomic.Int32

func TestMain(m *testing.M) { os.Exit(policyservicetesting.RunTests(m.Run)) }

// fixture is one test's policy namespaces, its Index, and an Informer backed by PolicyService.
type fixture struct {
	t     *testing.T
	index *Index
	// policy holds the PolicySets and PolicyBindings, callers the accounts they name, and elsewhere is a namespace
	// the Informer does not read.
	policy, callers, elsewhere string
	// identities is PolicyService over the policy namespace; the Informer's Identity view and f.identity use it.
	identities, otherPolicies *policyservicetesting.Fixture
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	prefix := fmt.Sprintf("test-%d", fixtures.Add(1))
	f := &fixture{
		t:      t,
		policy: prefix + "-policy", callers: prefix + "-callers", elsewhere: prefix + "-elsewhere",
	}
	f.identities = policyservicetesting.New(t, f.policy, peertls.SessionsURI)
	f.otherPolicies = policyservicetesting.New(t, f.elsewhere, peertls.SessionsURI)
	return f
}

// identity creates the Identity name through PolicyService and describes it.
func (f *fixture) identity(name string) auth.Identity {
	f.t.Helper()
	return f.identities.CreateIdentityAndWait(f.t, name)
}

// start runs an Informer over the fixture's policy namespace until the test ends.
func (f *fixture) start() {
	f.t.Helper()
	f.index = NewIndex(time.Second)
	informer, err := New(f.identities.Policy(), f.index, f.policy, f.identities.View())
	if err != nil {
		f.t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		informer.Run(ctx)
	}()
	f.t.Cleanup(func() {
		cancel()
		<-done
	})
}

// eventually waits for the condition; on giving up, it reports what each of lastSeen says.
func (f *fixture) eventually(what string, condition func() bool, lastSeen ...func() string) {
	f.t.Helper()
	eventually.Eventually(f.t, what, condition, lastSeen...)
}

func (f *fixture) available() bool { return f.index.Health.Available() }

func (f *fixture) policySet(name string, rules ...*resourcepb.Grant) *policypb.PolicySet {
	return &policypb.PolicySet{
		Identity: &policypb.PolicyResourceIdentity{Namespace: f.policy, Name: name},
		Spec:     &resourcepb.PolicySetSpec{Grants: rules},
	}
}

func (f *fixture) policyBinding(namespace, name string, subject reader.ServiceAccount, sets ...string) *policypb.PolicyBinding {
	return &policypb.PolicyBinding{
		Identity: &policypb.PolicyResourceIdentity{Namespace: namespace, Name: name},
		Spec:     &resourcepb.PolicyBindingSpec{Subject: &resourcepb.Subject{Namespace: subject.Namespace, Name: subject.Name}, PolicySetRefs: policyspec.RequestedSets(sets...)},
	}
}

// seed writes policy to the fixture for the given namespace; each has its own database.
func (f *fixture) seed(object interface {
	proto.Message
	GetIdentity() *policypb.PolicyResourceIdentity
},
) {
	f.t.Helper()
	service := f.identities
	if object.GetIdentity().GetNamespace() == f.elsewhere {
		service = f.otherPolicies
	}
	service.SeedPolicies(f.t, object)
}

func (f *fixture) set(name string) *policypb.PolicySet {
	f.t.Helper()
	return f.identities.DatabasePolicySet(f.t, name)
}

func (f *fixture) binding(namespace, name string) *policypb.PolicyBinding {
	f.t.Helper()
	service := f.identities
	if namespace == f.elsewhere {
		service = f.otherPolicies
	}
	return service.DatabasePolicyBinding(f.t, name)
}
