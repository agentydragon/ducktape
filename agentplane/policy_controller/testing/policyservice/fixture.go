package policyservice

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	resourcepb "github.com/agentydragon/ducktape/agentplane/policy/api/resourcev1"
	policyapi "github.com/agentydragon/ducktape/agentplane/policy/api/v1alpha1"
	"github.com/agentydragon/ducktape/agentplane/policy/identitycache"
	policypb "github.com/agentydragon/ducktape/agentplane/policy/v1"
	"github.com/agentydragon/ducktape/agentplane/policy_controller/internal/identitystore"
	"github.com/google/uuid"
	"google.golang.org/protobuf/encoding/protojson"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
)

// waitTimeout bounds a wait for a view to observe a write; a view that has not caught up by then is wedged.
const waitTimeout = 30 * time.Second

// Fixture is the production PolicyService over a test API server, plus every Identity view tests read through it.
// Once a view runs, tests change Identities only through its helpers, which write and then wait until every view
// the Fixture handed out has observed the write; a direct Identity write through Client fails the test.
//
// The Identity backend follows the test package's TestMain. With RunTests it is the database (`identity_store:
// database`, one PostgreSQL clone per Fixture) and Identities exist only through PolicyService, so any Identity
// write through Client fails the test; without it, Kubernetes.
type Fixture struct {
	t         *testing.T
	namespace string
	peer      identitycache.Peer
	policy    policypb.PolicyServiceClient
	manager   policypb.PolicyServiceClient
	// objects reaches the API server for PolicyService and out-of-band writes; it assigns UIDs to created Identities.
	objects client.WithWatch
	// records is the Identity record in database mode, nil in Kubernetes mode.
	records *identitystore.Store
	// guarded is what tests get: objects, refusing Identity writes once a view runs.
	guarded client.WithWatch
	started atomic.Bool
	// fail reports a refused direct write; it is t.Error except in the Fixture's own tests.
	fail func(message string)

	mu    sync.Mutex
	views []*identitycache.Cache
}

var errDirectIdentityWrite = errors.New("direct Identity write after an Identity view started: use the policyservice Fixture's " +
	"CreateIdentityAndWait, DeleteIdentityAndWait, ReplaceIdentityAndWait or DeleteOutOfBandAndWait, which wait until every view observes it")

// New serves PolicyService over objects, which may be the fake client or a kubefault client (see PassPolicyResources).
// clientURI reads and writes through PolicyService. In Kubernetes mode, seed Identities through Client before the
// first View; in database mode create them only through CreateIdentityAndWait.
func New(t *testing.T, objects client.WithWatch, namespace, clientURI string) *Fixture {
	t.Helper()
	return newFixtureWithPolicyStore(t, objects, namespace, clientURI, false)
}

// NewWithDatabasePolicies serves PolicySets, PolicyBindings and Identities from PostgreSQL.
// The package must call RunTests from TestMain.
func NewWithDatabasePolicies(t *testing.T, objects client.WithWatch, namespace, clientURI string) *Fixture {
	t.Helper()
	return newFixtureWithPolicyStore(t, objects, namespace, clientURI, true)
}

func newFixtureWithPolicyStore(t *testing.T, objects client.WithWatch, namespace, clientURI string, useDatabasePolicies bool) *Fixture {
	t.Helper()
	records := openRecords(t)
	assigning := interceptor.NewClient(objects, interceptor.Funcs{
		Create: func(ctx context.Context, source client.WithWatch, object client.Object, options ...client.CreateOption) error {
			if _, ok := object.(*policyapi.Identity); ok && object.GetUID() == "" {
				object.SetUID(types.UID(uuid.NewString()))
			}
			return source.Create(ctx, object, options...)
		},
	})
	var policies *identitystore.Store
	if useDatabasePolicies {
		if records == nil {
			t.Fatal("NewWithDatabasePolicies requires RunTests in TestMain")
		}
		policies = records
	}
	peer, managerPeer := serve(t, assigning, namespace, records, nil, clientURI, policies)
	connection, err := peer.Dial()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = connection.Close() })
	f := &Fixture{
		t: t, namespace: namespace, peer: peer, policy: policypb.NewPolicyServiceClient(connection), objects: assigning, records: records,
		fail: func(message string) { t.Error(message) },
	}
	if policies != nil {
		manager, err := managerPeer.Dial()
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = manager.Close() })
		f.manager = policypb.NewPolicyServiceClient(manager)
	}
	f.guarded = interceptor.NewClient(assigning, interceptor.Funcs{
		Create: func(ctx context.Context, source client.WithWatch, object client.Object, options ...client.CreateOption) error {
			if err := f.refuseIdentityWrite(object); err != nil {
				return err
			}
			return source.Create(ctx, object, options...)
		},
		Update: func(ctx context.Context, source client.WithWatch, object client.Object, options ...client.UpdateOption) error {
			if err := f.refuseIdentityWrite(object); err != nil {
				return err
			}
			return source.Update(ctx, object, options...)
		},
		Patch: func(ctx context.Context, source client.WithWatch, object client.Object, patch client.Patch, options ...client.PatchOption) error {
			if err := f.refuseIdentityWrite(object); err != nil {
				return err
			}
			return source.Patch(ctx, object, patch, options...)
		},
		Delete: func(ctx context.Context, source client.WithWatch, object client.Object, options ...client.DeleteOption) error {
			if err := f.refuseIdentityWrite(object); err != nil {
				return err
			}
			return source.Delete(ctx, object, options...)
		},
		DeleteAllOf: func(ctx context.Context, source client.WithWatch, object client.Object, options ...client.DeleteAllOfOption) error {
			if err := f.refuseIdentityWrite(object); err != nil {
				return err
			}
			return source.DeleteAllOf(ctx, object, options...)
		},
	})
	return f
}

// Namespace is the policy namespace PolicyService serves.
func (f *Fixture) Namespace() string { return f.namespace }

// Peer is PolicyService as a service under test reaches it. A view that service builds from Peer is not one the
// Fixture tracks, so its write helpers do not wait for it.
func (f *Fixture) Peer() identitycache.Peer { return f.peer }

// Policy is the fixture's authenticated PolicyService client.
func (f *Fixture) Policy() policypb.PolicyServiceClient { return f.policy }

// Client is the API client tests seed with: Identity creates get a UID, as the API server assigns one, and once a view
// runs (always, in database mode) an Identity create, update, patch or delete through it fails the test.
func (f *Fixture) Client() client.WithWatch { return f.guarded }

func (f *Fixture) refuseIdentityWrite(object client.Object) error {
	if _, ok := object.(*policyapi.Identity); !ok || (f.records == nil && !f.started.Load()) {
		return nil
	}
	f.fail(errDirectIdentityWrite.Error())
	return errDirectIdentityWrite
}

// View starts an Identity view of PolicyService, current on return, and tracks it: every write helper waits for it.
func (f *Fixture) View() *identitycache.Cache {
	f.t.Helper()
	view, stop, err := identitycache.Start(f.t.Context(), f.peer, 0)
	if err != nil {
		f.t.Fatal(err)
	}
	f.t.Cleanup(stop)
	if err := view.WaitCurrent(f.t.Context()); err != nil {
		f.t.Fatal(err)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.views = append(f.views, view)
	f.started.Store(true)
	return view
}

// SeedDatabasePolicySet writes a starting PolicySet as the fixture's policy manager.
func (f *Fixture) SeedDatabasePolicySet(t *testing.T, name string, spec policyapi.PolicySetSpec) {
	t.Helper()
	if f.manager == nil {
		t.Fatal("fixture has no policy manager")
	}
	document, err := json.Marshal(spec)
	if err != nil {
		t.Fatal(err)
	}
	wire := &resourcepb.PolicySetSpec{}
	if err := protojson.Unmarshal(document, wire); err != nil {
		t.Fatal(err)
	}
	if _, err := f.manager.CreatePolicySet(t.Context(), &policypb.CreatePolicySetRequest{Name: name, Spec: wire}); err != nil {
		t.Fatal(err)
	}
}

// DatabasePolicySets reads the fixture's policy records with their stored metadata.
func (f *Fixture) DatabasePolicySets(t *testing.T) []policyapi.PolicySet {
	t.Helper()
	records := f.policyRecords(t, identitystore.Set)
	result := make([]policyapi.PolicySet, len(records))
	for i, record := range records {
		if err := record.Decode(&result[i]); err != nil {
			t.Fatal(err)
		}
	}
	return result
}

// DatabasePolicyBindings reads the fixture's binding records with their stored metadata.
func (f *Fixture) DatabasePolicyBindings(t *testing.T) []policyapi.PolicyBinding {
	t.Helper()
	records := f.policyRecords(t, identitystore.Binding)
	result := make([]policyapi.PolicyBinding, len(records))
	for i, record := range records {
		if err := record.Decode(&result[i]); err != nil {
			t.Fatal(err)
		}
	}
	return result
}

func (f *Fixture) policyRecords(t *testing.T, kind identitystore.PolicyKind) []identitystore.PolicyRecord {
	t.Helper()
	if f.records == nil {
		t.Fatal("fixture has no policy database")
	}
	records, err := f.records.Policies(t.Context(), kind)
	if err != nil {
		t.Fatal(err)
	}
	return records
}

// DeleteDatabasePolicyBinding simulates an operator deleting a grant out of band.
func (f *Fixture) DeleteDatabasePolicyBinding(t *testing.T, name string) {
	t.Helper()
	if f.manager == nil {
		t.Fatal("fixture has no policy manager")
	}
	observed, err := f.manager.GetPolicyBinding(t.Context(), &policypb.GetPolicyBindingRequest{Name: name})
	if err != nil {
		t.Fatal(err)
	}
	uid := observed.GetBinding().GetIdentity().GetUid()
	if _, err := f.manager.DeletePolicyBinding(t.Context(), &policypb.DeletePolicyBindingRequest{Name: name, RecordUid: uid}); err != nil {
		t.Fatal(err)
	}
}

// CreateIdentityAndWait creates an Identity through PolicyService and returns once every view has it.
func (f *Fixture) CreateIdentityAndWait(t *testing.T, name string) auth.Identity {
	t.Helper()
	response, err := f.policy.CreateIdentity(t.Context(), &policypb.CreateIdentityRequest{Name: name, Description: "test Identity " + name})
	if err != nil {
		t.Fatalf("create Identity %q: %v", name, err)
	}
	f.waitAll(t, identitycache.Created(response.GetIdentity()))
	return auth.Identity{Name: name, UID: response.GetIdentity().GetIdentity().GetUid()}
}

// DeleteIdentityAndWait deletes identity through PolicyService and returns once every view has dropped it. It fails
// where PolicyService refuses: a Flux-managed Identity, one named by a PolicyBinding it does not own, or one a
// WorkloadCredential acts as. DeleteOutOfBandAndWait deletes those.
func (f *Fixture) DeleteIdentityAndWait(t *testing.T, identity auth.Identity) {
	t.Helper()
	if _, err := f.policy.DeleteIdentity(t.Context(), &policypb.DeleteIdentityRequest{Namespace: f.namespace, Name: identity.Name, Uid: identity.UID}); err != nil {
		t.Fatalf("delete Identity %+v: %v", identity, err)
	}
	f.waitAll(t, identitycache.Gone(identity.Name, identity.UID))
}

// DeleteOutOfBandAndWait deletes identity without PolicyService's refusals, as Flux pruning or kubectl would, and
// returns once every view has dropped it. The fixture's PolicyService names no WorkloadCredential namespaces, so it
// would not refuse every deletion production refuses; use this where production does. Kubernetes mode deletes the
// Identity CR at the API server; database mode deletes the record in the store.
func (f *Fixture) DeleteOutOfBandAndWait(t *testing.T, identity auth.Identity) {
	t.Helper()
	f.deleteOutOfBand(t, identity)
	f.waitAll(t, identitycache.Gone(identity.Name, identity.UID))
}

// ReplaceIdentityAndWait deletes identity and creates a same-named successor, as a re-applied manifest would, and
// returns the successor once every view has it. Kubernetes mode writes both at the API server; database mode deletes
// and creates the record in the store. Either way a reader may see the name absent in between.
func (f *Fixture) ReplaceIdentityAndWait(t *testing.T, identity auth.Identity) auth.Identity {
	t.Helper()
	f.deleteOutOfBand(t, identity)
	if f.records != nil {
		record, err := f.records.Create(t.Context(), identity.Name, "replacement Identity "+identity.Name, nil)
		if err != nil {
			t.Fatalf("create successor of Identity %+v: %v", identity, err)
		}
		created := auth.Identity{Name: record.Name, UID: record.UID.String()}
		f.waitAll(t, identitycache.Gone(identity.Name, identity.UID))
		f.waitAll(t, identitycache.Created(&policypb.Identity{Identity: &policypb.PolicyResourceIdentity{Namespace: f.namespace, Name: created.Name, Uid: created.UID}}))
		return created
	}
	successor := &policyapi.Identity{
		ObjectMeta: metav1.ObjectMeta{Namespace: f.namespace, Name: identity.Name},
		Spec:       policyapi.IdentitySpec{Description: "replacement Identity " + identity.Name},
	}
	if err := f.objects.Create(t.Context(), successor); err != nil {
		t.Fatalf("create successor of Identity %+v: %v", identity, err)
	}
	created := auth.Identity{Name: successor.Name, UID: string(successor.UID)}
	f.waitAll(t, identitycache.Gone(identity.Name, identity.UID))
	f.waitAll(t, identitycache.Created(&policypb.Identity{Identity: &policypb.PolicyResourceIdentity{Namespace: f.namespace, Name: created.Name, Uid: created.UID}}))
	return created
}

func (f *Fixture) deleteOutOfBand(t *testing.T, identity auth.Identity) {
	t.Helper()
	if f.records != nil {
		uid, err := uuid.Parse(identity.UID)
		if err != nil {
			t.Fatalf("Identity %+v has no database UID: %v", identity, err)
		}
		if _, err := f.records.Delete(t.Context(), identity.Name, uid, false); err != nil {
			t.Fatalf("delete Identity %+v in the store: %v", identity, err)
		}
		return
	}
	uid := types.UID(identity.UID)
	object := &policyapi.Identity{ObjectMeta: metav1.ObjectMeta{Namespace: f.namespace, Name: identity.Name}}
	if err := f.objects.Delete(t.Context(), object, client.Preconditions{UID: &uid}); err != nil {
		t.Fatalf("delete Identity %+v at the API server: %v", identity, err)
	}
}

func (f *Fixture) waitAll(t *testing.T, observation identitycache.Observation) {
	t.Helper()
	f.mu.Lock()
	views := append([]*identitycache.Cache(nil), f.views...)
	f.mu.Unlock()
	ctx, cancel := context.WithTimeout(t.Context(), waitTimeout)
	defer cancel()
	for i, view := range views {
		if err := view.WaitFor(ctx, observation); err != nil {
			t.Fatalf("view %d of %d did not observe %+v: %v", i+1, len(views), observation, err)
		}
	}
}
