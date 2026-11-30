package rpc

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"slices"
	"sync"
	"testing"
	"time"

	workloadapi "github.com/agentydragon/ducktape/agentplane/identity/credentials/api/v1alpha1"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	policyapi "github.com/agentydragon/ducktape/agentplane/policy/api/v1alpha1"
	policypb "github.com/agentydragon/ducktape/agentplane/policy/v1"
	"github.com/agentydragon/ducktape/agentplane/policy_controller/internal/identitystore"
	sandboxapi "github.com/agentydragon/ducktape/agentplane/sandboxes/api"
	"github.com/agentydragon/ducktape/agentplane/testing/grpcmethods"
	"github.com/agentydragon/ducktape/agentplane/testing/postgres"
	"github.com/google/uuid"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
)

var integrationDatabase *postgres.Database

// The fixture database stays empty: each test migrates a clone through identitystore.Open, as the service does.
func TestMain(m *testing.M) {
	os.Exit(postgres.RunIntegrationTests(m.Run, postgres.NoMigrations, &integrationDatabase))
}

var claimOwnerServices = map[string]ClaimOwnerKind{
	peertls.EnvironmentsURI: ClaimOwnerSandbox, peertls.SessionsURI: ClaimOwnerSession, peertls.MCPEdgeURI: ClaimOwnerConnection,
}

const (
	appURI      = peertls.AppURI
	providerURI = peertls.CentralSamplerURI
	policyNS    = "policies"
)

// backendFixture is the production PolicyService over one Identity backend: Kubernetes (a fake cluster) or the
// database (a PostgreSQL clone, with the fake cluster still holding PolicyBindings and PolicySets).
type backendFixture struct {
	database bool
	service  *Service
	// app reads and writes; provider only declares; unlisted holds no role.
	app, provider, unlisted policypb.PolicyServiceClient
	// owners are the claim owners by kind.
	owners map[ClaimOwnerKind]policypb.PolicyServiceClient
	kube   client.WithWatch
	store  *identitystore.Store
	url    string
}

func newKubeClient(t *testing.T, objects ...client.Object) client.WithWatch {
	t.Helper()
	scheme := runtime.NewScheme()
	for _, add := range []func(*runtime.Scheme) error{corev1.AddToScheme, policyapi.AddToScheme, sandboxapi.AddToScheme, workloadapi.AddToScheme} {
		if err := add(scheme); err != nil {
			t.Fatal(err)
		}
	}
	return interceptor.NewClient(fake.NewClientBuilder().WithScheme(scheme).WithObjects(objects...).Build(), interceptor.Funcs{
		// The API server assigns UIDs; the fake client does not.
		Create: func(ctx context.Context, source client.WithWatch, object client.Object, options ...client.CreateOption) error {
			if object.GetUID() == "" {
				object.SetUID(types.UID(uuid.NewString()))
			}
			return source.Create(ctx, object, options...)
		},
	})
}

// newBackendFixture serves a PolicyService over kube. With database set it keeps Identities in the database at url.
func newBackendFixture(t *testing.T, kube client.WithWatch, database bool, url string) *backendFixture {
	t.Helper()
	f := &backendFixture{database: database, kube: kube, url: url}
	var records *identitystore.Store
	if database {
		store, err := identitystore.Open(t.Context(), url, 8)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = store.Close() })
		if err := store.Listen(t.Context()); err != nil {
			t.Fatal(err)
		}
		f.store, records = store, store
	}
	service, err := New(policyNS, nil, kube, []string{appURI}, []string{appURI}, []string{providerURI}, claimOwnerServices, records)
	if err != nil {
		t.Fatal(err)
	}
	startInformers(t, service)
	if err := service.WaitCurrent(t.Context()); err != nil {
		t.Fatal(err)
	}
	methods, err := service.Methods()
	if err != nil {
		t.Fatal(err)
	}
	connection := grpcmethods.ServeTLSWithTimeout(t, time.Second, peertls.PolicyControllerURI, methods, func(server *grpc.Server) {
		policypb.RegisterPolicyServiceServer(server, service)
	}, appURI, providerURI, peertls.NotificationsURI, peertls.EnvironmentsURI, peertls.SessionsURI, peertls.MCPEdgeURI)
	f.service = service
	f.owners = map[ClaimOwnerKind]policypb.PolicyServiceClient{}
	for uri, kind := range claimOwnerServices {
		f.owners[kind] = policypb.NewPolicyServiceClient(grpcmethods.AsCaller(connection, uri))
	}
	f.app = policypb.NewPolicyServiceClient(grpcmethods.AsCaller(connection, appURI))
	f.provider = policypb.NewPolicyServiceClient(grpcmethods.AsCaller(connection, providerURI))
	f.unlisted = policypb.NewPolicyServiceClient(grpcmethods.AsCaller(connection, peertls.NotificationsURI))
	return f
}

func policySetObject(name string) *policyapi.PolicySet {
	return &policyapi.PolicySet{ObjectMeta: metav1.ObjectMeta{Namespace: policyNS, Name: name}}
}

// forEachBackend runs test once against the Kubernetes backend and once against the database backend.
func forEachBackend(t *testing.T, test func(t *testing.T, f *backendFixture)) {
	t.Helper()
	t.Run("kubernetes", func(t *testing.T) {
		test(t, newBackendFixture(t, newKubeClient(t, policySetObject("base")), false, ""))
	})
	t.Run("database", func(t *testing.T) {
		test(t, newBackendFixture(t, newKubeClient(t, policySetObject("base")), true, integrationDatabase.Clone(t)))
	})
}

func (f *backendFixture) create(t *testing.T, name string) *policypb.Identity {
	t.Helper()
	response, err := f.app.CreateIdentity(testContext(t), &policypb.CreateIdentityRequest{Name: name, Description: "test " + name})
	if err != nil {
		t.Fatalf("create %q: %v", name, err)
	}
	return response.GetIdentity()
}

func (f *backendFixture) deleteIdentity(t *testing.T, identity *policypb.Identity) *policypb.DeleteIdentityResponse {
	t.Helper()
	response, err := f.app.DeleteIdentity(testContext(t), &policypb.DeleteIdentityRequest{
		Namespace: policyNS, Name: identity.GetIdentity().GetName(), Uid: identity.GetIdentity().GetUid(),
	})
	if err != nil {
		t.Fatalf("delete %q: %v", identity.GetIdentity().GetName(), err)
	}
	return response
}

func wantCode(t *testing.T, what string, err error, want codes.Code) {
	t.Helper()
	if status.Code(err) != want {
		t.Fatalf("%s: %v, want %v", what, err, want)
	}
}

func TestCreateIsReadBackThroughGetIdentity(t *testing.T) {
	forEachBackend(t, func(t *testing.T, f *backendFixture) {
		created := f.create(t, "agent")
		got, err := f.app.GetIdentity(testContext(t), &policypb.GetIdentityRequest{Name: "agent"})
		if err != nil || got.GetIdentity().GetIdentity().GetUid() != created.GetIdentity().GetUid() ||
			got.GetIdentity().GetIdentity().GetNamespace() != policyNS || got.GetIdentity().GetSpec().GetDescription() != "test agent" {
			t.Fatalf("GetIdentity = %v, %v; want %v", got, err, created)
		}
		if f.database {
			if _, err := uuid.Parse(created.GetIdentity().GetUid()); err != nil || created.Revision == nil || created.GetDeclared() {
				t.Fatalf("database Identity = %v: want a UUID, a revision and no declaration", created)
			}
		} else if created.Revision != nil {
			t.Fatalf("Kubernetes Identity carries revision %d", created.GetRevision())
		}
		_, err = f.app.GetIdentity(testContext(t), &policypb.GetIdentityRequest{Name: "absent"})
		wantCode(t, "absent Identity", err, codes.NotFound)
		_, err = f.app.CreateIdentity(testContext(t), &policypb.CreateIdentityRequest{Name: "agent", Description: "again"})
		wantCode(t, "second create of one name", err, codes.AlreadyExists)
		_, err = f.app.CreateIdentity(testContext(t), &policypb.CreateIdentityRequest{Name: "other"})
		wantCode(t, "create without a description", err, codes.InvalidArgument)
		_, err = f.app.CreateIdentity(testContext(t), &policypb.CreateIdentityRequest{Name: "Not_DNS", Description: "x"})
		wantCode(t, "create with an invalid name", err, codes.InvalidArgument)
		_, err = f.unlisted.GetIdentity(testContext(t), &policypb.GetIdentityRequest{Name: "agent"})
		wantCode(t, "unlisted reader", err, codes.PermissionDenied)
	})
}

func TestIdempotentCreateRetryReturnsTheFirstIdentity(t *testing.T) {
	forEachBackend(t, func(t *testing.T, f *backendFixture) {
		request := &policypb.CreateIdentityRequest{Name: "keyed", Description: "test", IdempotencyKey: "launch-1"}
		first, err := f.app.CreateIdentity(testContext(t), request)
		if err != nil {
			t.Fatal(err)
		}
		retry, err := f.app.CreateIdentity(testContext(t), request)
		if err != nil || retry.GetIdentity().GetIdentity().GetUid() != first.GetIdentity().GetIdentity().GetUid() {
			t.Fatalf("retry = %v, %v; want the first Identity %v", retry, err, first)
		}
		_, err = f.app.CreateIdentity(testContext(t), &policypb.CreateIdentityRequest{Name: "keyed", Description: "changed", IdempotencyKey: "launch-1"})
		wantCode(t, "same key, other request", err, codes.AlreadyExists)
		_, err = f.app.CreateIdentity(testContext(t), &policypb.CreateIdentityRequest{Name: "keyed", Description: "test", IdempotencyKey: "launch-2"})
		wantCode(t, "other key, taken name", err, codes.AlreadyExists)
		long := make([]byte, 201)
		for i := range long {
			long[i] = 'k'
		}
		_, err = f.app.CreateIdentity(testContext(t), &policypb.CreateIdentityRequest{Name: "long", Description: "test", IdempotencyKey: string(long)})
		wantCode(t, "key over 200 characters", err, codes.InvalidArgument)
	})
}

func TestConcurrentCreatesOfOneNameHaveOneWinner(t *testing.T) {
	forEachBackend(t, func(t *testing.T, f *backendFixture) {
		const callers = 6
		codesSeen := make(chan codes.Code, callers)
		var wg sync.WaitGroup
		for range callers {
			wg.Go(func() {
				_, err := f.app.CreateIdentity(testContext(t), &policypb.CreateIdentityRequest{Name: "contested", Description: "test"})
				codesSeen <- status.Code(err)
			})
		}
		wg.Wait()
		close(codesSeen)
		winners := 0
		for code := range codesSeen {
			switch code {
			case codes.OK:
				winners++
			case codes.AlreadyExists:
			default:
				t.Errorf("a concurrent create ended with %v", code)
			}
		}
		if winners != 1 {
			t.Fatalf("%d creates of one name succeeded, want 1", winners)
		}
	})
}

func TestDeleteIdentityDeletesTheNamedIncarnationOnly(t *testing.T) {
	forEachBackend(t, func(t *testing.T, f *backendFixture) {
		identity := f.create(t, "agent")
		request := &policypb.DeleteIdentityRequest{Namespace: policyNS, Name: "agent", Uid: uuid.NewString()}
		_, err := f.app.DeleteIdentity(testContext(t), request)
		wantCode(t, "another incarnation", err, codes.Aborted)
		request.Uid = identity.GetIdentity().GetUid()
		request.ValidateOnly = true
		if response, err := f.app.DeleteIdentity(testContext(t), request); err != nil || response.Revision != nil {
			t.Fatalf("validate_only = %v, %v", response, err)
		}
		if _, err := f.app.GetIdentity(testContext(t), &policypb.GetIdentityRequest{Name: "agent"}); err != nil {
			t.Fatalf("validate_only deleted the Identity: %v", err)
		}
		request.ValidateOnly = false
		response := f.deleteIdentity(t, identity)
		if f.database == (response.Revision == nil) {
			t.Fatalf("delete revision = %v on the database=%t backend", response.Revision, f.database)
		}
		_, err = f.app.GetIdentity(testContext(t), &policypb.GetIdentityRequest{Name: "agent"})
		wantCode(t, "deleted Identity", err, codes.NotFound)
		_, err = f.app.DeleteIdentity(testContext(t), request)
		wantCode(t, "second delete", err, codes.NotFound)
		successor := f.create(t, "agent")
		if successor.GetIdentity().GetUid() == identity.GetIdentity().GetUid() {
			t.Fatal("a same-named successor reuses the UID")
		}
	})
}

func receive(t *testing.T, stream grpc.ServerStreamingClient[policypb.WatchIdentitiesResponse]) *policypb.WatchIdentitiesResponse {
	t.Helper()
	frame, err := stream.Recv()
	if err != nil {
		t.Fatal(err)
	}
	return frame
}

func watchIdentities(t *testing.T, f *backendFixture) grpc.ServerStreamingClient[policypb.WatchIdentitiesResponse] {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	t.Cleanup(cancel)
	stream, err := f.app.WatchIdentities(ctx, &policypb.WatchIdentitiesRequest{})
	if err != nil {
		t.Fatal(err)
	}
	return stream
}

func TestWatchIdentitiesSnapshotsInChunksThenFollowsChanges(t *testing.T) {
	forEachBackend(t, func(t *testing.T, f *backendFixture) {
		for i := range 70 {
			f.create(t, fmt.Sprintf("agent-%02d", i))
		}
		stream := watchIdentities(t, f)
		if first, second := receive(t, stream), receive(t, stream); len(first.GetSnapshot().GetIdentities()) != snapshotChunk ||
			len(second.GetSnapshot().GetIdentities()) != 70-snapshotChunk || first.Revision != nil || second.Revision != nil {
			t.Fatalf("snapshot chunks = %v, %v; want %d and %d Identities with no revision", first, second, snapshotChunk, 70-snapshotChunk)
		}
		complete := receive(t, stream)
		if complete.GetSnapshotComplete() == nil || f.database != (complete.Revision != nil) || (f.database && complete.GetRevision() != 70) {
			t.Fatalf("snapshot_complete = %v", complete)
		}

		late := f.create(t, "late")
		upsert := receive(t, stream)
		if upsert.GetUpsert().GetIdentity().GetUid() != late.GetIdentity().GetUid() || upsert.GetRevision() != late.GetRevision() {
			t.Fatalf("upsert = %v, want %v", upsert, late)
		}
		deleted := f.deleteIdentity(t, late)
		removed := receive(t, stream)
		if removed.GetRemoved().GetUid() != late.GetIdentity().GetUid() || removed.GetRevision() != deleted.GetRevision() {
			t.Fatalf("removed = %v, want the late Identity at revision %v", removed, deleted.Revision)
		}
		successor := f.create(t, "late")
		if upsert := receive(t, stream); upsert.GetUpsert().GetIdentity().GetUid() != successor.GetIdentity().GetUid() {
			t.Fatalf("upsert = %v, want the successor %v", upsert, successor)
		}
	})
}

func (f *backendFixture) bindings(t *testing.T) []string {
	t.Helper()
	var list policyapi.PolicyBindingList
	if err := f.kube.List(t.Context(), &list, client.InNamespace(policyNS)); err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, binding := range list.Items {
		names = append(names, binding.Name)
	}
	slices.Sort(names)
	return names
}

func TestOwnedBindingsFollowTheirIdentityInBothBackends(t *testing.T) {
	forEachBackend(t, func(t *testing.T, f *backendFixture) {
		doomed, kept := f.create(t, "doomed"), f.create(t, "kept")
		grant := func(identity *policypb.Identity, key string) string {
			response, err := f.app.GrantIdentityPolicyBinding(testContext(t), &policypb.GrantIdentityPolicyBindingRequest{
				IdentityName: identity.GetIdentity().GetName(), IdentityUid: identity.GetIdentity().GetUid(),
				PolicySets: []string{"base"}, IdempotencyKey: key,
			})
			if err != nil {
				t.Fatal(err)
			}
			return response.GetBinding().GetIdentity().GetName()
		}
		doomedGrant, keptGrant := grant(doomed, "a"), grant(kept, "b")
		if _, err := f.app.GrantIdentityPolicyBinding(testContext(t), &policypb.GrantIdentityPolicyBindingRequest{
			IdentityName: "doomed", IdentityUid: uuid.NewString(), PolicySets: []string{"base"},
		}); status.Code(err) != codes.NotFound {
			t.Fatalf("grant to another incarnation: %v", err)
		}

		f.deleteIdentity(t, doomed)
		if got, want := f.bindings(t), []string{keptGrant}; !slices.Equal(got, want) {
			t.Fatalf("bindings after the cascade = %v, want %v (the deleted Identity's was %s)", got, want, doomedGrant)
		}

		// A grant that raced the delete leaves a binding no live Identity owns; the sweeper removes it, and only it.
		orphan := &policyapi.PolicyBinding{
			ObjectMeta: metav1.ObjectMeta{Namespace: policyNS, Name: "orphan", Labels: map[string]string{policyapi.IdentityUIDLabel: doomed.GetIdentity().GetUid()}},
			Spec:       policyapi.PolicyBindingSpec{Subject: policyapi.Subject{Identity: &policyapi.IdentityRef{Name: "doomed"}}, PolicySets: []string{"base"}},
		}
		if err := f.kube.Create(t.Context(), orphan); err != nil {
			t.Fatal(err)
		}
		if err := f.service.SweepOrphanedBindings(t.Context()); err != nil {
			t.Fatal(err)
		}
		if got, want := f.bindings(t), []string{keptGrant}; !slices.Equal(got, want) {
			t.Fatalf("bindings after the sweep = %v, want %v", got, want)
		}
	})
}

func TestSandboxGrantResolvesItsIdentityInBothBackends(t *testing.T) {
	forEachBackend(t, func(t *testing.T, f *backendFixture) {
		identity := f.create(t, "agent-worker")
		sandbox := &sandboxapi.Sandbox{
			ObjectMeta: metav1.ObjectMeta{Namespace: policyNS, Name: "worker", UID: "sandbox-uid"},
			Spec:       sandboxapi.SandboxSpec{Identity: &sandboxapi.IdentityRef{Name: "agent-worker"}},
		}
		if err := f.kube.Create(t.Context(), sandbox); err != nil {
			t.Fatal(err)
		}
		granted, err := f.app.GrantSandboxPolicyBinding(testContext(t), &policypb.GrantSandboxPolicyBindingRequest{
			SandboxNamespace: policyNS, SandboxName: "worker", SandboxUid: string(sandbox.UID), PolicySets: []string{"base"},
		})
		if err != nil || granted.GetBinding().GetSpec().GetSubject().GetIdentity().GetName() != identity.GetIdentity().GetName() {
			t.Fatalf("grant = %v, %v", granted, err)
		}
		// The Sandbox's grant names the Identity without owning it, so the Identity is not deletable until it is revoked.
		if err := f.kube.Delete(t.Context(), &policyapi.PolicyBinding{ObjectMeta: metav1.ObjectMeta{Namespace: policyNS, Name: granted.GetBinding().GetIdentity().GetName()}}); err != nil {
			t.Fatal(err)
		}
		f.deleteIdentity(t, identity)
		_, err = f.app.GrantSandboxPolicyBinding(testContext(t), &policypb.GrantSandboxPolicyBindingRequest{
			SandboxNamespace: policyNS, SandboxName: "worker", SandboxUid: string(sandbox.UID), PolicySets: []string{"base"},
		})
		wantCode(t, "grant after the Identity was deleted", err, codes.FailedPrecondition)
	})
}

func TestDeclarationsAreOwnedByTheirProvider(t *testing.T) {
	f := newBackendFixture(t, newKubeClient(t, policySetObject("base")), true, integrationDatabase.Clone(t))
	declare := func(client policypb.PolicyServiceClient, name, description, declaration string) (*policypb.DeclareIdentityResponse, error) {
		return client.DeclareIdentity(testContext(t), &policypb.DeclareIdentityRequest{Name: name, Description: description, Declaration: declaration})
	}
	declared, err := declare(f.provider, "declared", "first", "declaration-a")
	if err != nil || !declared.GetIdentity().GetDeclared() || declared.GetIdentity().Revision == nil {
		t.Fatalf("Declare = %v, %v", declared, err)
	}
	uid := declared.GetIdentity().GetIdentity().GetUid()
	updated, err := declare(f.provider, "declared", "second", "declaration-a")
	if err != nil || updated.GetIdentity().GetIdentity().GetUid() != uid || updated.GetIdentity().GetSpec().GetDescription() != "second" ||
		updated.GetIdentity().GetRevision() <= declared.GetIdentity().GetRevision() {
		t.Fatalf("description update = %v, %v", updated, err)
	}
	_, err = declare(f.provider, "declared", "taken", "declaration-b")
	wantCode(t, "Declare under another declaration", err, codes.FailedPrecondition)
	f.create(t, "plain")
	_, err = declare(f.provider, "plain", "taken", "declaration-a")
	wantCode(t, "Declare over a CreateIdentity record", err, codes.FailedPrecondition)
	_, err = declare(f.provider, "", "x", "declaration-a")
	wantCode(t, "Declare without a name", err, codes.InvalidArgument)
	_, err = declare(f.app, "other", "x", "declaration-a")
	wantCode(t, "Declare by the writer", err, codes.PermissionDenied)
	_, err = f.provider.CreateIdentity(testContext(t), &policypb.CreateIdentityRequest{Name: "other", Description: "x"})
	wantCode(t, "CreateIdentity by the provider", err, codes.PermissionDenied)

	got, err := f.app.GetIdentity(testContext(t), &policypb.GetIdentityRequest{Name: "declared"})
	if err != nil || !got.GetIdentity().GetDeclared() {
		t.Fatalf("GetIdentity of a declared Identity = %v, %v", got, err)
	}
	_, err = f.app.DeleteIdentity(testContext(t), &policypb.DeleteIdentityRequest{Namespace: policyNS, Name: "declared", Uid: uid})
	wantCode(t, "DeleteIdentity of a declared Identity", err, codes.FailedPrecondition)

	withdraw := func(name, uid, declaration string) (*policypb.WithdrawDeclaredIdentityResponse, error) {
		return f.provider.WithdrawDeclaredIdentity(testContext(t), &policypb.WithdrawDeclaredIdentityRequest{Name: name, Uid: uid, Declaration: declaration})
	}
	_, err = withdraw("declared", uid, "declaration-b")
	wantCode(t, "Withdraw by another declaration", err, codes.FailedPrecondition)
	_, err = withdraw("declared", uuid.NewString(), "declaration-a")
	wantCode(t, "Withdraw of another incarnation", err, codes.FailedPrecondition)
	_, err = withdraw("declared", "not-a-uuid", "declaration-a")
	wantCode(t, "Withdraw with a malformed UID", err, codes.InvalidArgument)
	_, err = withdraw("plain", uuid.NewString(), "declaration-a")
	wantCode(t, "Withdraw of a CreateIdentity record", err, codes.FailedPrecondition)

	owned := &policyapi.PolicyBinding{
		ObjectMeta: metav1.ObjectMeta{Namespace: policyNS, Name: "declared-grant", Labels: map[string]string{policyapi.IdentityUIDLabel: uid}},
		Spec:       policyapi.PolicyBindingSpec{Subject: policyapi.Subject{Identity: &policyapi.IdentityRef{Name: "declared"}}, PolicySets: []string{"base"}},
	}
	if err := f.kube.Create(t.Context(), owned); err != nil {
		t.Fatal(err)
	}
	withdrawn, err := withdraw("declared", uid, "declaration-a")
	if err != nil || withdrawn.Revision == nil {
		t.Fatalf("Withdraw = %v, %v", withdrawn, err)
	}
	_, err = f.app.GetIdentity(testContext(t), &policypb.GetIdentityRequest{Name: "declared"})
	wantCode(t, "withdrawn Identity", err, codes.NotFound)
	if got := f.bindings(t); len(got) != 0 {
		t.Fatalf("bindings after Withdraw = %v, want its owned binding gone", got)
	}
	if again, err := withdraw("declared", uid, "declaration-a"); err != nil || again.Revision != nil {
		t.Fatalf("Withdraw of an absent Identity = %v, %v", again, err)
	}
}

func TestKubernetesBackendLeavesDeclaredRecordsUnimplemented(t *testing.T) {
	f := newBackendFixture(t, newKubeClient(t), false, "")
	_, err := f.provider.DeclareIdentity(testContext(t), &policypb.DeclareIdentityRequest{Name: "x", Description: "x", Declaration: "x"})
	wantCode(t, "Declare against Kubernetes", err, codes.Unimplemented)
}

func rawDatabase(t *testing.T, url string) *sql.DB {
	t.Helper()
	return postgres.Open(t, url)
}

func TestRevisionsAreMonotonicAcrossARestart(t *testing.T) {
	url := integrationDatabase.Clone(t)
	first := newBackendFixture(t, newKubeClient(t), true, url)
	kept, gone := first.create(t, "kept"), first.create(t, "gone")
	deleted := first.deleteIdentity(t, gone)
	if kept.GetRevision() != 1 || gone.GetRevision() != 2 || deleted.GetRevision() != 3 {
		t.Fatalf("revisions before the restart: %d, %d, %d", kept.GetRevision(), gone.GetRevision(), deleted.GetRevision())
	}
	if err := first.store.Close(); err != nil {
		t.Fatal(err)
	}

	second := newBackendFixture(t, newKubeClient(t), true, url)
	next := second.create(t, "next")
	if next.GetRevision() != 4 {
		t.Fatalf("revision after the restart = %d, want 4", next.GetRevision())
	}
	got, err := second.app.GetIdentity(testContext(t), &policypb.GetIdentityRequest{Name: "kept"})
	if err != nil || got.GetIdentity().GetRevision() != 1 || got.GetIdentity().GetIdentity().GetUid() != kept.GetIdentity().GetUid() {
		t.Fatalf("surviving Identity after the restart = %v, %v", got, err)
	}
	stream := watchIdentities(t, second)
	snapshot := receive(t, stream)
	if len(snapshot.GetSnapshot().GetIdentities()) != 2 {
		t.Fatalf("snapshot after the restart = %v", snapshot)
	}
	if complete := receive(t, stream); complete.GetRevision() != 4 {
		t.Fatalf("snapshot_complete after the restart = %v, want revision 4", complete)
	}
}

// A NOTIFY that no listener receives (here: none was sent) must not strand a stream: the recheck ticker re-reads.
func TestWatchRecoversFromALostNotifyThroughTheRecheckTicker(t *testing.T) {
	url := integrationDatabase.Clone(t)
	f := newBackendFixture(t, newKubeClient(t), true, url)
	stream := watchIdentities(t, f)
	// An empty record set sends no snapshot chunk.
	if first := receive(t, stream); first.GetSnapshotComplete() == nil {
		t.Fatalf("first frame = %v, want snapshot_complete", first)
	}
	db := rawDatabase(t, url)
	if _, err := db.ExecContext(t.Context(), `WITH bumped AS (UPDATE identity_revision SET revision = revision + 1 RETURNING revision)
		INSERT INTO identity (uid, name, description, revision, created_at) SELECT gen_random_uuid(), 'silent', 'written without a NOTIFY', revision, now() FROM bumped`); err != nil {
		t.Fatal(err)
	}
	frame := receive(t, stream)
	if frame.GetUpsert().GetIdentity().GetName() != "silent" || frame.GetRevision() != 1 {
		t.Fatalf("frame = %v, want the silent upsert at revision 1", frame)
	}
}
