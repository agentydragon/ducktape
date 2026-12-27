package environmentreader_test

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"sync/atomic"
	"testing"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/environmentreader"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/recordstore"
	recordstoretesting "github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/recordstore/testing"
	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	policyservicetesting "github.com/agentydragon/ducktape/agentplane/policy/testing/policyservice"
	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/environmentapi"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
)

var namespaces atomic.Int32

func TestMain(m *testing.M) {
	os.Exit(policyservicetesting.RunTests(func() int { return recordstoretesting.RunTests(m.Run) }))
}

type fixture struct {
	t         *testing.T
	namespace string
	// policy serves the namespace's Identities; tests create them only through it.
	policy *policyservicetesting.Fixture
	rows   *recordstore.Store
	db     *sql.DB
}

func newFixture(t *testing.T) fixture {
	t.Helper()
	f := fixture{t: t, namespace: fmt.Sprintf("test-%d", namespaces.Add(1))}
	f.policy = policyservicetesting.New(t, f.namespace, peertls.SandboxControllerURI)
	f.rows, f.db = recordstoretesting.Listening(t)
	return f
}

func (f fixture) reader() *environmentreader.Reader {
	f.t.Helper()
	reader, err := environmentreader.New(f.namespace, f.rows, f.identities())
	if err != nil {
		f.t.Fatal(err)
	}
	return reader
}

func (f fixture) identities() auth.IdentityUIDReader {
	f.t.Helper()
	return f.policy.View()
}

func (f fixture) environment(name string) *environmentapi.Environment {
	f.t.Helper()
	resource := &environmentapi.Environment{
		ObjectMeta: metav1.ObjectMeta{Namespace: f.namespace, Name: name},
		Spec:       environmentapi.EnvironmentSpec{Template: "test-template"},
	}
	recordstoretesting.Record(f.t, f.db, resource)
	return resource
}

func (f fixture) target(name string, uid types.UID) *environmentreader.Identity {
	return &environmentreader.Identity{Namespace: f.namespace, Name: name, Uid: string(uid)}
}

func TestGetReadsTheEnvironmentAndItsIdentity(t *testing.T) {
	f := newFixture(t)
	resource := f.environment("sandbox-a")
	view, err := f.reader().Get(context.Background(), "sandbox-a")
	if err != nil {
		t.Fatal(err)
	}
	if !proto.Equal(view.Identity, f.target("sandbox-a", resource.UID)) || view.Resource.Name != "sandbox-a" {
		t.Fatalf("view = %#v", view)
	}
}

// uidlessReader reads Sandboxes without their UID, which no record holds.
type uidlessReader struct{ environmentreader.Records }

func (r uidlessReader) Get(ctx context.Context, key types.NamespacedName) (*environmentapi.Environment, error) {
	object, err := r.Records.Get(ctx, key)
	if err == nil {
		object.UID = ""
	}
	return object, err
}

func TestGetRefusesWhatHasNoEnvironmentOrNoUsableIdentity(t *testing.T) {
	f := newFixture(t)
	f.environment("no-uid")
	reader, err := environmentreader.New(f.namespace, uidlessReader{f.rows}, f.identities())
	if err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]codes.Code{"absent": codes.NotFound, "no-uid": codes.Unavailable} {
		if _, err := reader.Get(context.Background(), name); status.Code(err) != want {
			t.Errorf("Get(%q) = %v, want %v", name, err, want)
		}
	}
}

func TestIncarnationHoldsARequestToTheEnvironmentItNames(t *testing.T) {
	f := newFixture(t)
	a, b := f.environment("sandbox-a"), f.environment("sandbox-b")
	reader := f.reader()
	cases := []struct {
		name, environment string
		uid               types.UID
		want              codes.Code
	}{
		{"named incarnation", "sandbox-a", a.UID, codes.OK},
		{"no name", "", a.UID, codes.InvalidArgument},
		{"no UID", "sandbox-a", "", codes.InvalidArgument},
		{"replaced incarnation", "sandbox-a", "uid-old", codes.NotFound},
		{"another Sandbox's UID", "sandbox-a", b.UID, codes.NotFound},
		{"no such Sandbox", "sandbox-c", "uid-c", codes.NotFound},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			view, err := reader.Incarnation(context.Background(), c.environment, string(c.uid))
			if status.Code(err) != c.want {
				t.Fatalf("code = %v (%v), want %v", status.Code(err), err, c.want)
			}
			if c.want == codes.OK && view.Identity.Uid != string(a.UID) {
				t.Fatalf("view = %#v", view)
			}
		})
	}
}

func TestNewRequiresANamespaceRecordsAndAnIdentityReader(t *testing.T) {
	f := newFixture(t)
	identities := f.identities()
	if _, err := environmentreader.New("", f.rows, identities); err == nil {
		t.Error("an empty namespace was accepted")
	}
	if _, err := environmentreader.New("test-namespace", nil, identities); err == nil {
		t.Error("missing records was accepted")
	}
	if _, err := environmentreader.New("test-namespace", f.rows, nil); err == nil {
		t.Error("a missing Identity reader was accepted")
	}
}

func TestExecutionIdentityReadsTheNamedIdentityOfTheExactLiveEnvironment(t *testing.T) {
	f := newFixture(t)
	named := &environmentapi.Environment{
		ObjectMeta: metav1.ObjectMeta{Namespace: f.namespace, Name: "names-identity"},
		Spec:       environmentapi.EnvironmentSpec{Template: "test-template", Identity: &environmentapi.IdentityRef{Name: "present-identity"}},
	}
	nameOnly := &environmentapi.Environment{
		ObjectMeta: metav1.ObjectMeta{Namespace: f.namespace, Name: "name-only-identity"},
		Spec:       environmentapi.EnvironmentSpec{Template: "test-template", Identity: &environmentapi.IdentityRef{Name: "present-identity"}},
	}
	dangling := &environmentapi.Environment{
		ObjectMeta: metav1.ObjectMeta{Namespace: f.namespace, Name: "names-missing-identity"},
		Spec:       environmentapi.EnvironmentSpec{Template: "test-template", Identity: &environmentapi.IdentityRef{Name: "missing-identity"}},
	}
	identity := f.policy.CreateIdentityAndWait(f.t, "present-identity")
	named.Spec.Identity.UID = identity.UID
	for _, environment := range []*environmentapi.Environment{named, nameOnly, dangling} {
		recordstoretesting.Record(f.t, f.db, environment)
	}
	unnamed := f.environment("names-no-identity")
	reader := f.reader()
	for _, tc := range []struct {
		name        string
		environment *environmentreader.Identity
		want        *identitypb.Identity
		found       bool
	}{
		{"named Identity", f.target("names-identity", named.UID), &identitypb.Identity{Name: "present-identity", Uid: identity.UID}, true},
		{"name only is not resolved", f.target("name-only-identity", nameOnly.UID), nil, false},
		{"names none", f.target("names-no-identity", unnamed.UID), nil, true},
		{"named Identity absent", f.target("names-missing-identity", dangling.UID), nil, false},
		{"replaced Sandbox", f.target("names-identity", "uid-replaced"), nil, false},
		{"absent Sandbox", f.target("absent", "uid-absent"), nil, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, found, err := reader.ExecutionIdentity(context.Background(), tc.environment)
			if err != nil || found != tc.found || !proto.Equal(got, tc.want) {
				t.Fatalf("ExecutionIdentity = %v, %v, %v; want %v, %v", got, found, err, tc.want, tc.found)
			}
		})
	}
}
