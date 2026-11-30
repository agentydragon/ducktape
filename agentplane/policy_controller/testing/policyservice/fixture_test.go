package policyservice

import (
	"testing"

	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	policyapi "github.com/agentydragon/ducktape/agentplane/policy/api/v1alpha1"
	"github.com/agentydragon/ducktape/agentplane/policy/identitycache"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	clientfake "sigs.k8s.io/controller-runtime/pkg/client/fake"
)

const testNamespace = "test-policy"

func newFixture(t *testing.T) *Fixture {
	t.Helper()
	scheme := runtime.NewScheme()
	if err := policyapi.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	return New(t, clientfake.NewClientBuilder().WithScheme(scheme).Build(), testNamespace, peertls.SandboxControllerURI)
}

func seededIdentity(name string) *policyapi.Identity {
	return &policyapi.Identity{ObjectMeta: metav1.ObjectMeta{Namespace: testNamespace, Name: name}, Spec: policyapi.IdentitySpec{Description: "seeded"}}
}

// wantView asserts the state of every view at once, with no waiting: the helpers must not return earlier.
func wantView(t *testing.T, views []*identitycache.Cache, name string, want *auth.Identity) {
	t.Helper()
	for i, view := range views {
		got, found, err := view.Lookup(name)
		if err != nil || found != (want != nil) || (want != nil && got != *want) {
			t.Fatalf("view %d Lookup(%q) = %+v, %v, %v; want %v", i, name, got, found, err, want)
		}
	}
}

func TestHelpersReturnOnlyOnceEveryViewObservedTheWrite(t *testing.T) {
	f := newFixture(t)
	views := []*identitycache.Cache{f.View(), f.View()}

	created := f.CreateIdentityAndWait(t, "agent")
	wantView(t, views, "agent", &created)

	replaced := f.ReplaceIdentityAndWait(t, created)
	if replaced.Name != created.Name || replaced.UID == "" || replaced.UID == created.UID {
		t.Fatalf("ReplaceIdentityAndWait = %+v, want a new UID for %+v", replaced, created)
	}
	wantView(t, views, "agent", &replaced)

	f.DeleteIdentityAndWait(t, replaced)
	wantView(t, views, "agent", nil)

	again := f.CreateIdentityAndWait(t, "agent")
	f.DeleteOutOfBandAndWait(t, again)
	wantView(t, views, "agent", nil)
}

func TestClientAssignsUIDsToSeededIdentities(t *testing.T) {
	f := newFixture(t)
	seed := seededIdentity("seeded")
	if err := f.Client().Create(t.Context(), seed); err != nil {
		t.Fatal(err)
	}
	if seed.UID == "" {
		t.Fatal("seeded Identity has no UID; the view would drop it")
	}
	view := f.View()
	wantView(t, []*identitycache.Cache{view}, "seeded", &auth.Identity{Name: "seeded", UID: string(seed.UID)})
}

func TestClientRefusesDirectIdentityWritesOnceAViewRuns(t *testing.T) {
	f := newFixture(t)
	var failures []string
	f.fail = func(message string) { failures = append(failures, message) }
	f.View()

	identity := seededIdentity("direct")
	if err := f.Client().Create(t.Context(), identity); err == nil {
		t.Fatal("direct Identity Create after the view started succeeded")
	}
	if err := f.Client().Delete(t.Context(), identity); err == nil {
		t.Fatal("direct Identity Delete after the view started succeeded")
	}
	if len(failures) != 2 {
		t.Fatalf("failures = %q, want one per refused write", failures)
	}
	set := &policyapi.PolicySet{ObjectMeta: metav1.ObjectMeta{Namespace: testNamespace, Name: "set"}}
	if err := f.Client().Create(t.Context(), set); err != nil {
		t.Fatalf("PolicySet Create after the view started: %v", err)
	}
	if len(failures) != 2 {
		t.Fatalf("failures = %q, want none for a PolicySet", failures)
	}
}
