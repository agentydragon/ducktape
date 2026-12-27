package policycontroller

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/api/environmentpb"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/client/reference"
	"github.com/agentydragon/ducktape/agentplane/policy/api/policypb"
	resourcepb "github.com/agentydragon/ducktape/agentplane/policy/api/resourcev1"
	"github.com/agentydragon/ducktape/agentplane/policy/internal/identitystore"
	recordspb "github.com/agentydragon/ducktape/agentplane/policy/internal/identitystore/records"
	"github.com/agentydragon/ducktape/agentplane/policy/internal/rpc"
	kubernetespb "github.com/agentydragon/ducktape/agentplane/proto/kubernetes"
	"github.com/agentydragon/ducktape/agentplane/testing/postgres"
	"github.com/google/uuid"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"
	"k8s.io/apimachinery/pkg/types"
)

var controllerDatabase *postgres.Database

func TestMain(m *testing.M) {
	os.Exit(postgres.RunIntegrationTests(m.Run, postgres.NoMigrations, &controllerDatabase))
}

func TestStaleBindingCannotExpire(t *testing.T) {
	ctx := t.Context()
	store, err := identitystore.Open(ctx, controllerDatabase.Clone(t), 4)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	now := time.Now()
	binding := &recordspb.PolicyBinding{Generation: 1, Spec: &resourcepb.PolicyBindingSpec{
		ExpiresAt: timestamppb.New(now.Add(-time.Minute)), Subject: &resourcepb.Subject{Namespace: "tools", Name: "bound"},
		PolicySetRefs: []*resourcepb.SetReference{{Uid: uuid.NewString()}},
	}}
	insertPolicy(t, store, identitystore.Binding, "renewed", binding)
	oldGeneration, err := store.Policy(ctx, identitystore.Binding, "renewed")
	if err != nil {
		t.Fatal(err)
	}
	renewed := proto.CloneOf(binding)
	renewed.Spec.ExpiresAt = nil
	renewed.Generation++
	updateStoredPolicy(t, store, identitystore.Binding, "renewed", renewed)
	oldUID := oldGeneration
	stored := proto.CloneOf(oldGeneration.Proto.(*recordspb.PolicyBinding))
	stored.Generation = renewed.Generation
	oldUID.Proto, oldUID.UID = stored, uuid.New()
	for change, stale := range map[string]identitystore.PolicyRecord{"generation": oldGeneration, "uid": oldUID} {
		if _, _, err := expireBinding(ctx, store, stale, now); !errors.Is(err, identitystore.ErrPolicyChanged) {
			t.Fatalf("expiry with stale %s: %v", change, err)
		}
	}
}

type testEnvironments map[types.UID]error

func (e testEnvironments) GetEnvironment(
	_ context.Context, request *environmentpb.GetEnvironmentRequest, _ ...grpc.CallOption,
) (*environmentpb.GetEnvironmentResponse, error) {
	if err := e[types.UID(request.GetEnvironmentUid())]; err != nil {
		return nil, err
	}
	return &environmentpb.GetEnvironmentResponse{Environment: &environmentpb.EnvironmentDescriptor{}}, nil
}

func TestPolicyRecordsGoWithTheirEnvironment(t *testing.T) {
	store := openControllerStore(t)
	const namespace = "policy-test"
	owned := func(name string, environment types.UID) {
		insertPolicy(t, store, identitystore.Binding, name, &recordspb.PolicyBinding{
			Generation: 1,
			OwnerReferences: []*kubernetespb.OwnerReference{{
				ApiVersion: reference.EnvironmentAPIVersion, Kind: reference.SandboxKind, Name: "test-sandbox-" + name, Uid: string(environment),
			}},
			Spec: &resourcepb.PolicyBindingSpec{
				Subject: &resourcepb.Subject{Namespace: namespace, Name: "bound"}, PolicySetRefs: []*resourcepb.SetReference{{Uid: uuid.NewString()}},
			},
		})
	}
	live, gone, unanswered := types.UID(uuid.NewString()), types.UID(uuid.NewString()), types.UID(uuid.NewString())
	owned("test-live", live)
	owned("test-gone", gone)
	owned("test-unanswered", unanswered)
	for name, uid := range map[string]types.UID{"typed-live": live, "typed-gone": gone, "typed-unanswered": unanswered} {
		owner := &policypb.PolicyEnvironmentOwner{Uid: string(uid)}
		insertPolicy(t, store, identitystore.Set, name, &recordspb.PolicySet{Generation: 1, EnvironmentOwner: owner, Spec: &resourcepb.PolicySetSpec{}})
		insertPolicy(t, store, identitystore.Binding, name, &recordspb.PolicyBinding{
			Generation: 1, EnvironmentOwner: owner,
			Spec: &resourcepb.PolicyBindingSpec{Subject: &resourcepb.Subject{Namespace: namespace, Name: "bound"}, PolicySetRefs: []*resourcepb.SetReference{{Uid: uuid.NewString()}}},
		})
	}
	r := &OwnerCleanup{Policies: store, Environments: testEnvironments{
		gone:       status.Error(codes.NotFound, "environment not found"),
		unanswered: status.Error(codes.Unavailable, "Environments is restarting"),
	}}
	if err := r.refresh(t.Context()); err == nil {
		t.Fatal("a Sandbox owner EnvironmentService did not answer for went unreported")
	}
	for _, kind := range []identitystore.PolicyKind{identitystore.Binding, identitystore.Set} {
		for name, kept := range map[string]bool{"typed-live": true, "typed-gone": false, "typed-unanswered": true} {
			_, err := store.Policy(t.Context(), kind, name)
			if (kept && err != nil) || (!kept && !errors.Is(err, identitystore.ErrPolicyNotFound)) {
				t.Errorf("%s %s: read %v, want it kept: %v", kind, name, err, kept)
			}
		}
	}
	for name, kept := range map[string]bool{"test-live": true, "test-gone": false, "test-unanswered": true} {
		_, err := store.Policy(t.Context(), identitystore.Binding, name)
		if errors.Is(err, identitystore.ErrPolicyNotFound) == kept {
			t.Errorf("binding %s: read %v, want it kept: %v", name, err, kept)
		}
	}
}

type currentEnvironment struct {
	descriptor *environmentpb.EnvironmentDescriptor
}

func (e *currentEnvironment) GetEnvironment(_ context.Context, req *environmentpb.GetEnvironmentRequest, _ ...grpc.CallOption) (*environmentpb.GetEnvironmentResponse, error) {
	if req.GetEnvironmentUid() != e.descriptor.GetUid() {
		return nil, status.Error(codes.NotFound, "Environment replaced")
	}
	return &environmentpb.GetEnvironmentResponse{Environment: e.descriptor}, nil
}

func TestLauncherGrantCleanupAfterEnvironmentNameReuse(t *testing.T) {
	ctx := t.Context()
	store := openControllerStore(t)
	identity, err := store.Create(ctx, "launcher", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	uid := identity.UID.String()
	env := &currentEnvironment{descriptor: &environmentpb.EnvironmentDescriptor{Name: "target", Uid: uuid.NewString(), IdentityUid: &uid}}
	service, err := rpc.New("policies", nil, env, nil, nil, nil, nil, store)
	if err != nil {
		t.Fatal(err)
	}
	cleanup := &OwnerCleanup{Policies: store, Environments: env}
	// Use the same Identity and session_read rule across both incarnations.
	// Only the Environment owner distinguishes the otherwise identical grants.
	req := &policypb.PutSandboxLauncherGrantRequest{EnvironmentUid: env.descriptor.Uid, IdentityUid: uid, ExecutionIdentityUid: uid, Grants: []string{"session_read"}}
	issue := func() (uuid.UUID, uuid.UUID) {
		t.Helper()
		if _, err := service.PutSandboxLauncherGrant(ctx, req); err != nil {
			t.Fatal(err)
		}
		set, err := store.Policy(ctx, identitystore.Set, "target.launcher")
		if err != nil {
			t.Fatal(err)
		}
		binding, err := store.Policy(ctx, identitystore.Binding, "target.launcher")
		if err != nil {
			t.Fatal(err)
		}
		return set.UID, binding.UID
	}
	oldSet, oldBinding := issue()
	env.descriptor.Uid = uuid.NewString()
	req.EnvironmentUid = env.descriptor.Uid
	if _, err := service.PutSandboxLauncherGrant(ctx, req); status.Code(err) != codes.AlreadyExists {
		t.Fatalf("replacement adopted old grant: %v", err)
	}
	revoke := &policypb.RevokeSandboxPolicyBindingRequest{EnvironmentUid: req.EnvironmentUid, BindingUid: oldBinding.String()}
	if _, err := service.RevokeSandboxPolicyBinding(ctx, revoke); status.Code(err) != codes.Aborted {
		t.Fatalf("replacement revoked old grant: %v", err)
	}
	if err := cleanup.refresh(ctx); err != nil {
		t.Fatal(err)
	}
	newSet, newBinding := issue()
	if newSet == oldSet || newBinding == oldBinding {
		t.Fatal("replacement reused a policy UID")
	}
	if err := cleanup.refresh(ctx); err != nil {
		t.Fatal(err)
	}
	if set, binding := issue(); set != newSet || binding != newBinding {
		t.Fatal("cleanup removed the replacement grant")
	}
	if _, err := service.RevokeSandboxPolicyBinding(ctx, revoke); status.Code(err) != codes.NotFound {
		t.Fatalf("stale binding UID: %v", err)
	}
	revoke.BindingUid = newBinding.String()
	if _, err := service.RevokeSandboxPolicyBinding(ctx, revoke); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Policy(ctx, identitystore.Binding, "target.launcher"); !errors.Is(err, identitystore.ErrPolicyNotFound) {
		t.Fatalf("revoked binding: %v", err)
	}
}

// openControllerStore gives each test an isolated catalog and its production change feed.
func openControllerStore(t *testing.T) *identitystore.Store {
	t.Helper()
	store, err := identitystore.Open(t.Context(), controllerDatabase.Clone(t), 8)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	if err := store.Listen(t.Context()); err != nil {
		t.Fatal(err)
	}
	return store
}

// insertPolicy seeds the controller's input records, including owner references
// and conditions that production controllers may have already written.
func insertPolicy(t *testing.T, store *identitystore.Store, kind identitystore.PolicyKind, name string, stored proto.Message) {
	t.Helper()
	record := identitystore.PolicyRecord{Kind: kind, Name: name, UID: uuid.New(), Proto: stored}
	if err := store.PolicyTransaction(t.Context(), func(tx *identitystore.PolicyTx) error { return tx.Insert(&record) }); err != nil {
		t.Fatal(err)
	}
}

func updateStoredPolicy(t *testing.T, store *identitystore.Store, kind identitystore.PolicyKind, name string, stored proto.Message) {
	t.Helper()
	if err := store.PolicyTransaction(t.Context(), func(tx *identitystore.PolicyTx) error {
		record, err := tx.Policy(kind, name)
		if err != nil {
			return err
		}
		record.Proto = stored
		return tx.Update(&record)
	}); err != nil {
		t.Fatal(err)
	}
}
