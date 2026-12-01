package policyservice

import (
	"os"
	"testing"

	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	policyapi "github.com/agentydragon/ducktape/agentplane/policy/api/v1alpha1"
	"github.com/agentydragon/ducktape/agentplane/policy/identitycache"
	"github.com/agentydragon/ducktape/agentplane/testing/kubeapiserver"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	clientfake "sigs.k8s.io/controller-runtime/pkg/client/fake"
)

const testNamespace = "test-policy"

func TestMain(m *testing.M) { os.Exit(RunTests(m.Run)) }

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

func TestDatabaseClientRefusesIdentityWritesBeforeAnyView(t *testing.T) {
	f := newFixture(t)
	failed := false
	f.fail = func(string) { failed = true }
	if err := f.Client().Create(t.Context(), seededIdentity("seeded")); err == nil || !failed {
		t.Fatalf("database-mode Identity Create through Client = %v, failed=%v; want a refusal", err, failed)
	}
}

func TestForTestIsOneFixturePerTest(t *testing.T) {
	api := kubeapiserver.StartForTest(t)
	if _, err := api.ServiceAccount(t.Context(), auth.Account{Namespace: testNamespace, Name: "namespace-maker"}); err != nil {
		t.Fatal(err)
	}
	first := ForTest(t, api.Config, testNamespace, peertls.SandboxControllerURI)
	if again := ForTest(t, api.Config, testNamespace, peertls.SandboxControllerURI); again != first {
		t.Fatal("ForTest returned a second Fixture to the same test")
	}
	if other := ForTest(t, api.Config, testNamespace+"-other", peertls.SandboxControllerURI); other == first {
		t.Fatal("ForTest shared a Fixture across namespaces")
	}
	if other := ForTest(t, api.Config, testNamespace, peertls.NotificationsURI); other == first {
		t.Fatal("ForTest shared a Fixture across client URIs")
	}
	created := first.CreateIdentityAndWait(t, "for-test")
	wantView(t, []*identitycache.Cache{first.View()}, "for-test", &created)

	t.Run("subtest", func(t *testing.T) {
		if ForTest(t, api.Config, testNamespace, peertls.SandboxControllerURI) == first {
			t.Fatal("a subtest got its parent Fixture")
		}
	})
	held := false
	fixturesForTest.Range(func(key, _ any) bool {
		held = key.(forTestKey).t.Name() != t.Name()
		return !held
	})
	if held {
		t.Fatal("ForTest still holds the Fixture of a finished subtest")
	}
}
