package rpc

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"buf.build/go/protovalidate"
	"github.com/agentydragon/ducktape/agentplane/grpc/requestvalidation"
	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	"github.com/agentydragon/ducktape/agentplane/policy/api/policypb"
	resourcepb "github.com/agentydragon/ducktape/agentplane/policy/api/resourcev1"
	"github.com/agentydragon/ducktape/agentplane/policy/internal/identitystore"
	recordspb "github.com/agentydragon/ducktape/agentplane/policy/internal/identitystore/records"
	"github.com/agentydragon/ducktape/agentplane/testing/grpcmethods"
	"github.com/google/uuid"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"
)

type policyFixture struct {
	operator, provider, actions, proxy, environmentController policypb.PolicyServiceClient
	store                                                     *identitystore.Store
	database                                                  string
}

// openPolicyFixture serves PolicyService, with EnvironmentService describing Environments.
func openPolicyFixture(t *testing.T, environments ...*environmentRecord) policyFixture {
	t.Helper()
	return openPolicyFixtureWithOptions(t, nil, environments...)
}

func openPolicyFixtureWithOptions(t *testing.T, options []grpc.ServerOption, environments ...*environmentRecord) policyFixture {
	t.Helper()
	database := integrationDatabase.Clone(t)
	store := openListeningStore(t, database)
	readers := []string{
		peertls.AppURI, peertls.CrossplaneProviderAgentplaneURI, peertls.ActionsURI, peertls.EgressProxyURI,
		peertls.EnvironmentControllerURI,
	}
	writers := []string{peertls.AppURI, peertls.CrossplaneProviderAgentplaneURI, peertls.ActionsURI, peertls.EgressProxyURI}
	service, err := New(policyNS, nil, newTestEnvironments(environments...), testDirectMethods(readers, writers, peertls.CrossplaneProviderAgentplaneURI), nil, store)
	if err != nil {
		t.Fatal(err)
	}
	methods, err := service.Methods()
	if err != nil {
		t.Fatal(err)
	}
	connection := grpcmethods.ServeTLSWithOptions(t, 5*time.Second, peertls.PolicyControllerURI, methods, options, func(server *grpc.Server) {
		policypb.RegisterPolicyServiceServer(server, service)
	}, readers...)
	newClient := func(id string) policypb.PolicyServiceClient {
		return policypb.NewPolicyServiceClient(grpcmethods.AsCaller(connection, id))
	}
	return policyFixture{
		operator: newClient(peertls.AppURI), provider: newClient(peertls.CrossplaneProviderAgentplaneURI),
		actions: newClient(peertls.ActionsURI), proxy: newClient(peertls.EgressProxyURI),
		environmentController: newClient(peertls.EnvironmentControllerURI), store: store, database: database,
	}
}

func TestPolicySetPreservesActionOrderAndCreateReceipt(t *testing.T) {
	f := openPolicyFixture(t)
	ctx := t.Context()
	spec := &resourcepb.PolicySetSpec{Grants: []*resourcepb.Grant{exactActions(nil, "inspect", "write")}}
	create := &policypb.CreatePolicySetRequest{Name: "approvals", IdempotencyKey: "key", Spec: spec}
	created, err := f.provider.CreatePolicySet(ctx, create)
	if err != nil || !proto.Equal(created.GetPolicySet().GetSpec(), spec) {
		t.Fatalf("create = %v, %v", created, err)
	}
	retry, err := f.provider.CreatePolicySet(ctx, create)
	if err != nil || !proto.Equal(created, retry) {
		t.Fatalf("retry = %v, %v", retry, err)
	}
	reordered := proto.CloneOf(spec)
	slices.Reverse(reordered.Grants[0].GetAutoApprove().Actions["group"].Names)
	create.Spec = reordered
	_, err = f.provider.CreatePolicySet(ctx, create)
	wantCode(t, "different request with the same create key", err, codes.AlreadyExists)
	update := &policypb.UpdatePolicySetRequest{RecordUid: created.PolicySet.Identity.Uid, Spec: reordered}
	got, err := f.provider.UpdatePolicySet(ctx, update)
	if err != nil || !proto.Equal(got.GetPolicySet().GetSpec(), reordered) || !proto.Equal(got.GetPolicySet().GetIdentity(), created.GetPolicySet().GetIdentity()) {
		t.Fatalf("replacement = %v, %v", got, err)
	}
	again, err := f.provider.UpdatePolicySet(ctx, update)
	if err != nil || !proto.Equal(got, again) {
		t.Fatalf("repeated update = %v, %v", again, err)
	}
}

func TestStoragePoolReadPolicy(t *testing.T) {
	f := openPolicyFixture(t)
	request := &policypb.CreatePolicySetRequest{Name: "pool-read", IdempotencyKey: "pool", Spec: &resourcepb.PolicySetSpec{Grants: []*resourcepb.Grant{{Permission: &resourcepb.Grant_ReadStoragePoolInventory{ReadStoragePoolInventory: &resourcepb.ReadStoragePoolInventory{}}}}}}
	result, err := f.provider.CreatePolicySet(t.Context(), request)
	if err != nil || result.PolicySet.Spec.Grants[0].GetReadStoragePoolInventory() == nil {
		t.Fatalf("pool read: %v, %v", result, err)
	}
	request.Spec.Grants[0].GetReadStoragePoolInventory().ProtoReflect().SetUnknown([]byte{8, 1})
	_, err = f.provider.CreatePolicySet(t.Context(), request)
	wantCode(t, "unknown pool selector", err, codes.InvalidArgument)
}

func TestVolumeAccessPolicy(t *testing.T) {
	f := openPolicyFixtureWithOptions(t, requestvalidation.ServerOptions())
	const pool = "00000000-0000-4000-8000-000000000abc"
	create := resourcepb.VolumeAccess_OPERATION_CREATE
	remove := resourcepb.VolumeAccess_OPERATION_DELETE
	for _, test := range []struct {
		name  string
		pools []string
		ops   []resourcepb.VolumeAccess_Operation
		valid bool
	}{
		{"create and delete", []string{pool}, []resourcepb.VolumeAccess_Operation{create, remove}, true},
		{"create only", []string{pool}, []resourcepb.VolumeAccess_Operation{create}, true},
		{"no pool", nil, []resourcepb.VolumeAccess_Operation{create}, false},
		{"pool name", []string{"test-ssd"}, []resourcepb.VolumeAccess_Operation{create}, false},
		{"upper case pool", []string{strings.ToUpper(pool)}, []resourcepb.VolumeAccess_Operation{create}, false},
		{"zero pool", []string{"00000000-0000-0000-0000-000000000000"}, []resourcepb.VolumeAccess_Operation{create}, false},
		{"duplicate pool", []string{pool, pool}, []resourcepb.VolumeAccess_Operation{create}, false},
		{"no operation", []string{pool}, nil, false},
		{"unspecified operation", []string{pool}, []resourcepb.VolumeAccess_Operation{resourcepb.VolumeAccess_OPERATION_UNSPECIFIED}, false},
		{"undefined operation", []string{pool}, []resourcepb.VolumeAccess_Operation{99}, false},
		{"duplicate operation", []string{pool}, []resourcepb.VolumeAccess_Operation{create, create}, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			grant := &resourcepb.VolumeAccess{PoolUids: test.pools, Operations: test.ops}
			id := "test-volume-" + strings.ReplaceAll(test.name, " ", "-")
			spec := &resourcepb.PolicySetSpec{Grants: []*resourcepb.Grant{{Permission: &resourcepb.Grant_Volume{Volume: grant}}}}
			got, err := f.provider.CreatePolicySet(t.Context(), &policypb.CreatePolicySetRequest{Name: id, IdempotencyKey: id, Spec: spec})
			if !test.valid {
				wantCode(t, "invalid Volume grant", err, codes.InvalidArgument)
				if test.name == "upper case pool" || test.name == "zero pool" {
					if !strings.Contains(status.Convert(err).Message(), "canonical nonzero UUID") {
						t.Fatalf("expected the additional pool pin check, got %v", err)
					}
				}
				return
			}
			if err != nil || !proto.Equal(got.GetPolicySet().GetSpec(), spec) {
				t.Fatalf("stored Volume grant = %v, %v; want %v", got, err, spec)
			}
		})
	}
}

func TestLlmRoutePolicy(t *testing.T) {
	f := openPolicyFixture(t)
	routes := &resourcepb.LlmRouteAccess{Names: []string{"test-provider/test-shape/test-route"}}
	request := &policypb.CreatePolicySetRequest{Name: "test-routes", IdempotencyKey: "routes", Spec: &resourcepb.PolicySetSpec{Grants: []*resourcepb.Grant{{Permission: &resourcepb.Grant_LlmRoute{LlmRoute: routes}}}}}
	result, err := f.provider.CreatePolicySet(t.Context(), request)
	if err != nil || !proto.Equal(result.GetPolicySet().GetSpec().GetGrants()[0].GetLlmRoute(), routes) {
		t.Fatalf("route set: %v, %v", result, err)
	}
	request.Name, request.IdempotencyKey = "test-repeated-routes", "repeated"
	routes.Names = append(routes.Names, routes.Names[0])
	_, err = f.provider.CreatePolicySet(t.Context(), request)
	wantCode(t, "repeated route", err, codes.InvalidArgument)
}

func TestEnvironmentPolicyAcceptsEveryOperation(t *testing.T) {
	f := openPolicyFixture(t)
	environment := &resourcepb.EnvironmentAccess{
		Operations: []resourcepb.EnvironmentAccess_Operation{
			resourcepb.EnvironmentAccess_OPERATION_READ,
			resourcepb.EnvironmentAccess_OPERATION_RESUME,
			resourcepb.EnvironmentAccess_OPERATION_BIND_SESSION,
			resourcepb.EnvironmentAccess_OPERATION_SUSPEND,
			resourcepb.EnvironmentAccess_OPERATION_CONFIGURE,
			resourcepb.EnvironmentAccess_OPERATION_CREATE,
			resourcepb.EnvironmentAccess_OPERATION_DELETE,
		},
		Environments: []*resourcepb.EnvironmentSelector{{BoundIdentity: &resourcepb.BoundIdentitySelector{Self: true}}},
	}
	request := &policypb.CreatePolicySetRequest{Name: "test-environment-operations", IdempotencyKey: "operations", Spec: &resourcepb.PolicySetSpec{Grants: []*resourcepb.Grant{{Permission: &resourcepb.Grant_Environment{Environment: environment}}}}}
	result, err := f.provider.CreatePolicySet(t.Context(), request)
	if err != nil || !proto.Equal(result.GetPolicySet().GetSpec().GetGrants()[0].GetEnvironment(), environment) {
		t.Fatalf("environment set: %v, %v", result, err)
	}
	request.Name, request.IdempotencyKey = "test-repeated-operation", "repeated"
	environment.Operations = []resourcepb.EnvironmentAccess_Operation{resourcepb.EnvironmentAccess_OPERATION_SUSPEND, resourcepb.EnvironmentAccess_OPERATION_SUSPEND}
	_, err = f.provider.CreatePolicySet(t.Context(), request)
	wantCode(t, "repeated operation", err, codes.InvalidArgument)
}

func TestEnvironmentCreatePolicyRefusesAnyNonSelfSelector(t *testing.T) {
	f := openPolicyFixture(t)
	const pin = "00000000-0000-4000-8000-000000000008"
	for name, selector := range map[string]*resourcepb.EnvironmentSelector{
		"pinned-identity":  {BoundIdentity: &resourcepb.BoundIdentitySelector{Uid: pin}},
		"environment-only": {Environment: &resourcepb.EnvironmentTarget{Uid: pin}},
		"environment-and-self": {
			Environment:   &resourcepb.EnvironmentTarget{Uid: pin},
			BoundIdentity: &resourcepb.BoundIdentitySelector{Self: true},
		},
	} {
		t.Run(name, func(t *testing.T) {
			request := &policypb.CreatePolicySetRequest{
				Name: "test-environment-" + name, IdempotencyKey: name,
				Spec: &resourcepb.PolicySetSpec{Grants: []*resourcepb.Grant{{Permission: &resourcepb.Grant_Environment{
					Environment: &resourcepb.EnvironmentAccess{
						Operations:   []resourcepb.EnvironmentAccess_Operation{resourcepb.EnvironmentAccess_OPERATION_CREATE},
						Environments: []*resourcepb.EnvironmentSelector{selector},
					},
				}}}},
			}
			_, err := f.provider.CreatePolicySet(t.Context(), request)
			wantCode(t, name, err, codes.InvalidArgument)
		})
	}
}

func TestPolicyCatalogUsesFencedCRUDAndWatches(t *testing.T) {
	f := openPolicyFixture(t)
	ctx := testContext(t)
	ss, err := f.actions.WatchPolicySets(ctx, &policypb.WatchPolicySetsRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if frame, err := ss.Recv(); err != nil || frame.GetCaughtUp() == nil {
		t.Fatalf("empty catalog snapshot = %v, %v", frame, err)
	}
	create := &policypb.CreatePolicySetRequest{Name: "base", IdempotencyKey: "original", Spec: egressPolicySpec("example.org")}
	_, err = f.operator.CreatePolicySet(ctx, create)
	wantCode(t, "generic grant writer cannot create policies", err, codes.PermissionDenied)
	set, err := f.provider.CreatePolicySet(ctx, create)
	if err != nil {
		t.Fatal(err)
	}
	uid := set.GetPolicySet().GetIdentity().GetUid()
	if retry, err := f.provider.CreatePolicySet(ctx, create); err != nil || retry.GetPolicySet().GetIdentity().GetUid() != uid {
		t.Fatalf("keyed create retry = %v, %v", retry, err)
	}
	if frame, err := ss.Recv(); err != nil || frame.GetUpsert().GetIdentity().GetUid() != uid {
		t.Fatalf("new policy event = %v, %v", frame, err)
	}
	get := &policypb.GetPolicySetRequest{Name: create.Name, CreateIdempotencyKey: create.IdempotencyKey}
	_, err = f.operator.GetPolicySet(ctx, get)
	wantCode(t, "another reader cannot find the create receipt", err, codes.NotFound)
	got, err := f.provider.GetPolicySet(ctx, get)
	if err != nil || got.GetPolicySet().GetIdentity().GetUid() != uid {
		t.Fatalf("own keyed Get = %v, %v", got, err)
	}
	changed := proto.CloneOf(create)
	changed.Spec = egressPolicySpec("changed.example.org")
	_, err = f.provider.CreatePolicySet(ctx, changed)
	wantCode(t, "another spec with the same create key", err, codes.AlreadyExists)
	update, err := f.provider.UpdatePolicySet(ctx, &policypb.UpdatePolicySetRequest{Name: create.Name, RecordUid: uid, Spec: changed.Spec})
	if err != nil || update.GetPolicySet().GetIdentity().GetUid() != uid || update.GetPolicySet().GetGeneration() != 2 {
		t.Fatalf("policy update = %v, %v", update, err)
	}
	if frame, err := ss.Recv(); err != nil || frame.GetUpsert().GetGeneration() != 2 {
		t.Fatalf("updated policy event = %v, %v", frame, err)
	}
	if retry, err := f.provider.CreatePolicySet(ctx, create); err != nil || !proto.Equal(retry.GetPolicySet(), update.GetPolicySet()) {
		t.Fatalf("original create after update = %v, %v", retry, err)
	}
	_, err = f.provider.CreatePolicySet(ctx, changed)
	wantCode(t, "update does not replace create receipt", err, codes.AlreadyExists)
	deleteSet := &policypb.DeletePolicySetRequest{Name: create.Name, RecordUid: uid}
	if _, err := f.provider.DeletePolicySet(ctx, deleteSet); err != nil {
		t.Fatal(err)
	}
	if frame, err := ss.Recv(); err != nil || frame.GetRemoved().GetUid() != uid {
		t.Fatalf("removed policy event = %v, %v", frame, err)
	}
	changed.IdempotencyKey = "successor"
	replacement, err := f.provider.CreatePolicySet(ctx, changed)
	if err != nil || replacement.GetPolicySet().GetIdentity().GetUid() == uid {
		t.Fatalf("replacement policy = %v, %v", replacement, err)
	}
	_, err = f.provider.GetPolicySet(ctx, get)
	wantCode(t, "keyed Get does not adopt the replacement", err, codes.NotFound)
	_, err = f.provider.CreatePolicySet(ctx, create)
	wantCode(t, "keyed Create does not adopt the replacement", err, codes.AlreadyExists)
	_, err = f.provider.DeletePolicySet(ctx, deleteSet)
	wantCode(t, "stale Delete does not delete the replacement", err, codes.Aborted)
	_, err = f.provider.DeletePolicySet(ctx, &policypb.DeletePolicySetRequest{RecordUid: uid})
	wantCode(t, "Delete by the deleted UID alone", err, codes.NotFound)
	if got, err := f.provider.GetPolicySet(ctx, &policypb.GetPolicySetRequest{Name: create.Name}); err != nil ||
		got.GetPolicySet().GetIdentity().GetUid() != replacement.GetPolicySet().GetIdentity().GetUid() {
		t.Fatalf("policy set after stale deletes = %v, %v; want the replacement", got, err)
	}
}

func TestBoundIdentityPinsSurviveReplacement(t *testing.T) {
	f := openPolicyFixture(t)
	ctx := testContext(t)
	create := func() string {
		t.Helper()
		created, err := f.operator.CreateIdentity(ctx, &policypb.CreateIdentityRequest{Name: "worker", Description: "target"})
		if err != nil {
			t.Fatal(err)
		}
		return created.GetIdentity().GetIdentity().GetUid()
	}
	uid := create()
	bound := &resourcepb.BoundIdentitySelector{Uid: uid}
	spec := &resourcepb.PolicySetSpec{Grants: []*resourcepb.Grant{{Permission: &resourcepb.Grant_Environment{Environment: &resourcepb.EnvironmentAccess{Operations: []resourcepb.EnvironmentAccess_Operation{resourcepb.EnvironmentAccess_OPERATION_READ}, Environments: []*resourcepb.EnvironmentSelector{{BoundIdentity: bound}}}}}}}
	request := &policypb.CreatePolicySetRequest{Name: "worker-read", Spec: spec}
	created, err := f.provider.CreatePolicySet(ctx, request)
	if err != nil {
		t.Fatal(err)
	}
	check := func(set *policypb.PolicySet, want string) {
		t.Helper()
		if got := set.GetSpec().GetGrants()[0].GetEnvironment().GetEnvironments()[0].GetBoundIdentity(); got.GetUid() != want {
			t.Fatalf("bound Identity = %v, want only UID %q", got, want)
		}
	}
	check(created.GetPolicySet(), uid)
	if _, err := f.operator.DeleteIdentity(ctx, &policypb.DeleteIdentityRequest{Name: "worker", Namespace: policyNS, Uid: uid}); err != nil {
		t.Fatal(err)
	}
	replacement := create()
	update := &policypb.UpdatePolicySetRequest{Name: request.Name, RecordUid: created.GetPolicySet().GetIdentity().GetUid(), Spec: spec}
	spec.Grants[0].GetEnvironment().Operations = []resourcepb.EnvironmentAccess_Operation{resourcepb.EnvironmentAccess_OPERATION_RESUME}
	_, err = f.provider.UpdatePolicySet(ctx, update)
	wantCode(t, "stale explicit target", err, codes.NotFound)
	bound.Uid = replacement
	changed, err := f.provider.UpdatePolicySet(ctx, update)
	if err != nil {
		t.Fatal(err)
	}
	check(changed.GetPolicySet(), replacement)
	spec.Grants[0].GetEnvironment().Environments[0].Environment = &resourcepb.EnvironmentTarget{Uid: uuid.NewString()}
	changed, err = f.provider.UpdatePolicySet(ctx, update)
	if err != nil {
		t.Fatal(err)
	}
	got := changed.GetPolicySet().GetSpec().GetGrants()[0].GetEnvironment().GetEnvironments()[0]
	if !proto.Equal(got, spec.Grants[0].GetEnvironment().Environments[0]) {
		t.Fatalf("UID-only selector changed on write: %v", got)
	}
	bound.Uid = ""
	_, err = f.provider.UpdatePolicySet(ctx, update)
	wantCode(t, "missing bound Identity UID", err, codes.InvalidArgument)
}

// Grant JSON uses the same selector keys as the Crossplane PolicySet schema.
func TestEnvironmentTargetJSON(t *testing.T) {
	for key, message := range map[string]proto.Message{
		"environment": &resourcepb.EnvironmentSelector{Environment: &resourcepb.EnvironmentTarget{Uid: "target"}},
	} {
		data, err := protojson.Marshal(message)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(data), `"`+key+`":`) {
			t.Errorf("missing grant key %q in %s", key, data)
		}
	}
}

func TestSubjectEncoding(t *testing.T) {
	for json, wire := range map[string]string{
		`{"identity":{"uid":"u"}}`: "\x1a\x03\x12\x01u",
		`{"allIdentities":true}`:   "\x20\x01",
		`{"allIdentities":false}`:  "\x20\x00",
	} {
		var fromWire, fromJSON resourcepb.Subject
		if err := proto.Unmarshal([]byte(wire), &fromWire); err != nil {
			t.Fatal(err)
		}
		if err := protojson.Unmarshal([]byte(json), &fromJSON); err != nil {
			t.Fatal(err)
		}
		if !proto.Equal(&fromWire, &fromJSON) {
			t.Errorf("wire decoded to %v, JSON decoded to %v", &fromWire, &fromJSON)
		}
		if got, err := proto.Marshal(&fromJSON); err != nil || string(got) != wire {
			t.Errorf("%s encoded to %x, %v, want %x", json, got, err, wire)
		}
	}
	if err := protojson.Unmarshal([]byte(`{"identity":{"uid":"u"},"allIdentities":true}`), &resourcepb.Subject{}); err == nil {
		t.Fatal("accepted both subject selectors")
	}
}

func TestAllIdentitiesBindingIsManagerOnly(t *testing.T) {
	f := openPolicyFixture(t)
	ctx := testContext(t)
	set, err := f.provider.CreatePolicySet(ctx, &policypb.CreatePolicySetRequest{Name: "base", Spec: egressPolicySpec("example.org")})
	if err != nil {
		t.Fatal(err)
	}
	request := &policypb.CreatePolicyBindingRequest{Name: "everyone", Spec: &resourcepb.PolicyBindingSpec{
		Subject: &resourcepb.Subject{Selector: &resourcepb.Subject_AllIdentities{AllIdentities: true}}, PolicySetRefs: []*resourcepb.SetReference{{Uid: set.GetPolicySet().GetIdentity().GetUid()}},
	}}
	_, err = f.actions.CreatePolicyBinding(ctx, request)
	wantCode(t, "unauthorized actor", err, codes.PermissionDenied)
	wantCode(t, "single-Identity subject", validateSubject(request.Spec.Subject), codes.InvalidArgument)
	created, err := f.provider.CreatePolicyBinding(ctx, request)
	if err != nil {
		t.Fatal(err)
	}
	b := created.Binding
	if !b.Spec.Subject.GetAllIdentities() || b.Spec.Subject.GetIdentity() != nil || b.Spec.PolicySetRefs[0].Uid != set.PolicySet.Identity.Uid {
		t.Fatalf("unresolved all-Identities grant: %v", b)
	}
	update := &policypb.UpdatePolicyBindingRequest{Name: request.Name, RecordUid: b.Identity.Uid, Spec: b.Spec}
	for _, subject := range []*resourcepb.Subject{
		{},
		{Selector: &resourcepb.Subject_AllIdentities{AllIdentities: false}},
	} {
		update.Spec.Subject = subject
		_, err = f.provider.UpdatePolicyBinding(ctx, update)
		wantCode(t, "conflicting or missing subject", err, codes.InvalidArgument)
	}
	update.Spec.Subject = request.Spec.Subject
	// PolicyService keeps times at PostgreSQL's microsecond precision.
	update.Spec.ExpiresAt = timestamppb.New(time.Now().Add(time.Hour).Truncate(time.Microsecond))
	updated, err := f.provider.UpdatePolicyBinding(ctx, update)
	if err != nil || !proto.Equal(updated.Binding.Spec, update.Spec) {
		t.Fatalf("update: %v, %v", updated, err)
	}
}

// A PolicySet stays while any binding grants it; the refusal names those bindings.
func TestDeletePolicySetIsRefusedWhileBindingsGrantIt(t *testing.T) {
	f := openPolicyFixture(t)
	ctx := testContext(t)
	agentUID := f.createIdentity(t, "agent")
	sets := map[string]string{}
	for _, name := range []string{"granted", "other"} {
		created, err := f.provider.CreatePolicySet(ctx, &policypb.CreatePolicySetRequest{Name: name, Spec: egressPolicySpec("example.org")})
		if err != nil {
			t.Fatal(err)
		}
		sets[name] = created.GetPolicySet().GetIdentity().GetUid()
	}
	bindings := map[string]string{}
	for name, spec := range map[string]*resourcepb.PolicyBindingSpec{
		"to-agent": {
			Subject:       &resourcepb.Subject{Selector: &resourcepb.Subject_Identity{Identity: &resourcepb.IdentityRef{Uid: agentUID}}},
			PolicySetRefs: []*resourcepb.SetReference{{Uid: sets["other"]}, {Uid: sets["granted"]}},
		},
		"to-everyone": {
			Subject: &resourcepb.Subject{Selector: &resourcepb.Subject_AllIdentities{AllIdentities: true}}, PolicySetRefs: []*resourcepb.SetReference{{Uid: sets["granted"]}},
		},
		"other-only": {
			Subject: &resourcepb.Subject{Selector: &resourcepb.Subject_AllIdentities{AllIdentities: true}}, PolicySetRefs: []*resourcepb.SetReference{{Uid: sets["other"]}},
		},
	} {
		created, err := f.provider.CreatePolicyBinding(ctx, &policypb.CreatePolicyBindingRequest{Name: name, Spec: spec})
		if err != nil {
			t.Fatal(err)
		}
		bindings[name] = created.GetBinding().GetIdentity().GetUid()
	}
	deleteGranted := &policypb.DeletePolicySetRequest{RecordUid: sets["granted"]}
	_, err := f.provider.DeletePolicySet(ctx, deleteGranted)
	wantCode(t, "delete of a granted PolicySet", err, codes.FailedPrecondition)
	if got, want := refusalViolations(err), []string{"PolicyBinding/to-agent", "PolicyBinding/to-everyone"}; !slices.Equal(got, want) {
		t.Fatalf("refusal names %v, want %v", got, want)
	}
	if _, err := f.provider.GetPolicySet(ctx, &policypb.GetPolicySetRequest{Name: "granted"}); err != nil {
		t.Fatalf("refused delete removed the set: %v", err)
	}
	for _, name := range []string{"to-agent", "to-everyone"} {
		if _, err := f.provider.DeletePolicyBinding(ctx, &policypb.DeletePolicyBindingRequest{RecordUid: bindings[name]}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := f.provider.DeletePolicySet(ctx, deleteGranted); err != nil {
		t.Fatalf("delete once no binding grants the set: %v", err)
	}
}

// retiredServiceAccountSubject is the ServiceAccount subject an older client still encodes in the retired fields 1 and 2.
func retiredServiceAccountSubject() *resourcepb.Subject {
	subject := &resourcepb.Subject{}
	subject.ProtoReflect().SetUnknown([]byte("\x0a\x0btest-agents\x12\x0atest-agent"))
	return subject
}

func TestPolicyBindingRefusesARetiredServiceAccountSubject(t *testing.T) {
	f := openPolicyFixture(t)
	ctx := testContext(t)
	agentUID := f.createIdentity(t, "agent")
	request := &policypb.CreatePolicyBindingRequest{Name: "standing", Spec: &resourcepb.PolicyBindingSpec{
		Subject: retiredServiceAccountSubject(), PolicySetRefs: []*resourcepb.SetReference{{Uid: uuid.NewString()}},
	}}
	_, err := f.provider.CreatePolicyBinding(ctx, request)
	wantCode(t, "ServiceAccount subject", err, codes.InvalidArgument)
	set, err := f.provider.CreatePolicySet(ctx, &policypb.CreatePolicySetRequest{Name: "base", Spec: egressPolicySpec("example.org")})
	if err != nil {
		t.Fatal(err)
	}
	request.Spec.PolicySetRefs[0].Uid = set.GetPolicySet().GetIdentity().GetUid()
	request.Spec.Subject = &resourcepb.Subject{Selector: &resourcepb.Subject_Identity{Identity: &resourcepb.IdentityRef{Uid: agentUID}}}
	created, err := f.provider.CreatePolicyBinding(ctx, request)
	if err != nil {
		t.Fatal(err)
	}
	request.Spec.Subject = retiredServiceAccountSubject()
	_, err = f.provider.UpdatePolicyBinding(ctx, &policypb.UpdatePolicyBindingRequest{
		Name: request.Name, RecordUid: created.GetBinding().GetIdentity().GetUid(), Spec: request.Spec,
	})
	wantCode(t, "retarget to ServiceAccount", err, codes.InvalidArgument)
}

func TestPolicyBindingWatchesAndIdentityReference(t *testing.T) {
	f := openPolicyFixture(t)
	ctx := testContext(t)
	subject, err := f.operator.CreateIdentity(ctx, &policypb.CreateIdentityRequest{Name: "agent", Description: "bound"})
	if err != nil {
		t.Fatal(err)
	}
	stream, err := f.actions.WatchPolicyBindings(ctx, &policypb.WatchPolicyBindingsRequest{
		Selector: &policypb.WatchPolicyBindingsRequest_EveryBinding{EveryBinding: true},
	})
	if err != nil {
		t.Fatal(err)
	}
	if frame, err := stream.Recv(); err != nil || frame.GetCaughtUp() == nil {
		t.Fatalf("empty binding catalog snapshot = %v, %v", frame, err)
	}
	setUIDs := map[string]string{}
	for _, name := range []string{"base", "other"} {
		set, err := f.provider.CreatePolicySet(ctx, &policypb.CreatePolicySetRequest{Name: name, Spec: egressPolicySpec("example.org")})
		if err != nil {
			t.Fatal(err)
		}
		setUIDs[name] = set.GetPolicySet().GetIdentity().GetUid()
	}
	request := &policypb.CreatePolicyBindingRequest{
		Name: "standing", IdempotencyKey: "standing",
		Spec: &resourcepb.PolicyBindingSpec{
			Subject: &resourcepb.Subject{Selector: &resourcepb.Subject_Identity{Identity: &resourcepb.IdentityRef{Uid: subject.GetIdentity().GetIdentity().GetUid()}}}, PolicySetRefs: []*resourcepb.SetReference{{Uid: setUIDs["base"]}},
		},
	}
	first, err := f.provider.CreatePolicyBinding(ctx, request)
	if err != nil {
		t.Fatal(err)
	}
	uid := first.GetBinding().GetIdentity().GetUid()
	if got := first.GetBinding().GetSpec().GetSubject().GetIdentity().GetUid(); got != subject.GetIdentity().GetIdentity().GetUid() {
		t.Fatalf("typed binding subject Identity UID = %q, want %q", got, subject.GetIdentity().GetIdentity().GetUid())
	}
	if frame, err := stream.Recv(); err != nil || frame.GetUpsert().GetIdentity().GetUid() != uid {
		t.Fatalf("new binding event = %v, %v", frame, err)
	}
	_, err = f.operator.DeleteIdentity(ctx, &policypb.DeleteIdentityRequest{
		Name: "agent", Namespace: policyNS, Uid: subject.GetIdentity().GetIdentity().GetUid(),
	})
	wantCode(t, "standing binding blocks Identity deletion", err, codes.FailedPrecondition)
	report := &policypb.ReportPolicyBindingConditionRequest{
		Name: request.Name, Uid: uid,
		Generation: 1, Condition: &resourcepb.Condition{Type: "EgressReady", Status: "True", Reason: "Applied"},
	}
	_, err = f.actions.ReportPolicyBindingCondition(ctx, report)
	wantCode(t, "wrong condition owner", err, codes.PermissionDenied)
	_, err = f.proxy.ReportPolicyBindingCondition(ctx, report)
	wantCode(t, "proxy can no longer report conditions", err, codes.PermissionDenied)
	report.Condition.Type = "ActionsReady"
	_, err = f.actions.ReportPolicyBindingCondition(ctx, report)
	wantCode(t, "Action Service no longer reports PolicyBinding conditions", err, codes.PermissionDenied)
	report.Condition.Type = "EnvironmentReady"
	report.Condition.Message = "controller\x00message"
	report.Name = "another"
	_, err = f.environmentController.ReportPolicyBindingCondition(ctx, report)
	wantCode(t, "wrong binding name", err, codes.Aborted)
	report.Name = ""
	if _, err = f.environmentController.ReportPolicyBindingCondition(ctx, report); err != nil {
		t.Fatal(err)
	}
	frame, err := stream.Recv()
	conditions := frame.GetUpsert().GetStatus().GetConditions()
	if err != nil || len(conditions) != 1 || conditions[0].GetType() != "EnvironmentReady" ||
		conditions[0].GetMessage() != report.Condition.Message {
		t.Fatalf("reader status event = %v, %v", frame, err)
	}
	other, err := f.provider.GetPolicySet(ctx, &policypb.GetPolicySetRequest{Name: "other"})
	if err != nil {
		t.Fatal(err)
	}
	request.Spec = proto.CloneOf(first.GetBinding().GetSpec())
	request.Spec.PolicySetRefs = []*resourcepb.SetReference{{Uid: other.GetPolicySet().GetIdentity().GetUid()}}
	changed, err := f.provider.UpdatePolicyBinding(ctx, &policypb.UpdatePolicyBindingRequest{
		RecordUid: uid, Spec: request.Spec,
	})
	if err != nil || changed.GetBinding().GetIdentity().GetUid() != uid || changed.GetBinding().GetGeneration() != 2 {
		t.Fatalf("binding update = %v, %v", changed, err)
	}
	_, err = f.environmentController.ReportPolicyBindingCondition(ctx, report)
	wantCode(t, "stale reader generation", err, codes.Aborted)
	if _, err := f.provider.DeletePolicyBinding(ctx, &policypb.DeletePolicyBindingRequest{RecordUid: uid}); err != nil {
		t.Fatal(err)
	}
}

func egressPolicySpec(host string) *resourcepb.PolicySetSpec {
	return &resourcepb.PolicySetSpec{Grants: []*resourcepb.Grant{{Permission: &resourcepb.Grant_Http{Http: &resourcepb.HttpAccess{Hosts: []string{host}}}}}}
}

func TestGrantAndIdentityDeletionFenceAcrossReplicas(t *testing.T) {
	f := openPolicyFixture(t)
	ctx := testContext(t)
	if _, err := f.provider.CreatePolicySet(ctx, &policypb.CreatePolicySetRequest{Name: "base", Spec: egressPolicySpec("example.org")}); err != nil {
		t.Fatal(err)
	}

	var previous *policypb.GrantIdentityPolicyBindingRequest
	for range 8 {
		ctx := testContext(t)
		created, err := f.operator.CreateIdentity(ctx, &policypb.CreateIdentityRequest{Name: "same-name", Description: "one incarnation"})
		if err != nil {
			t.Fatal(err)
		}
		if previous != nil {
			_, err := f.actions.GrantIdentityPolicyBinding(ctx, previous)
			wantCode(t, "old grant cannot follow a same-name replacement", err, codes.NotFound)
		}
		uid := created.GetIdentity().GetIdentity().GetUid()
		request := &policypb.GrantIdentityPolicyBindingRequest{
			IdentityName: "same-name", IdentityUid: uid,
			PolicySets: []string{"base"}, ExpiresAt: timestamppb.New(time.Now().Add(time.Hour)), IdempotencyKey: "launch",
		}
		grant := make(chan error, 1)
		go func() {
			_, err := f.actions.GrantIdentityPolicyBinding(ctx, request)
			grant <- err
		}()
		if _, err := f.operator.DeleteIdentity(ctx, &policypb.DeleteIdentityRequest{
			Name: "same-name", Namespace: policyNS, Uid: uid,
		}); err != nil {
			t.Fatal(err)
		}
		if err := <-grant; err != nil {
			wantCode(t, "grant lost the deletion race", err, codes.NotFound)
		}
		records, err := f.store.Policies(ctx, identitystore.Binding)
		if err != nil || len(records) != 0 {
			t.Fatalf("grant survived Identity deletion: %v, %v", records, err)
		}
		_, err = f.actions.GrantIdentityPolicyBinding(ctx, request)
		wantCode(t, "old UID cannot grant", err, codes.NotFound)
		previous = request
	}
}

func (f policyFixture) createIdentity(t *testing.T, name string) string {
	t.Helper()
	result, err := f.operator.CreateIdentity(testContext(t), &policypb.CreateIdentityRequest{Name: name, Description: "test"})
	if err != nil {
		t.Fatal(err)
	}
	return result.GetIdentity().GetIdentity().GetUid()
}

func TestListPolicyBindingsReadsLiveGrantsForExactIdentity(t *testing.T) {
	f := openPolicyFixture(t)
	ctx := testContext(t)
	const setName = "test-readable-set"
	set, err := f.provider.CreatePolicySet(ctx, &policypb.CreatePolicySetRequest{
		Name: setName, Spec: egressPolicySpec("test-allowed.example"),
	})
	if err != nil {
		t.Fatal(err)
	}
	const secondName = "test-second-set"
	second, err := f.provider.CreatePolicySet(ctx, &policypb.CreatePolicySetRequest{
		Name: secondName, Spec: egressPolicySpec("test-other.example"),
	})
	if err != nil {
		t.Fatal(err)
	}
	subject := f.createIdentity(t, "test-binding-subject")
	other := f.createIdentity(t, "test-other-subject")
	grant := func(uid, name string, expires *timestamppb.Timestamp) *policypb.PolicyBinding {
		t.Helper()
		created, err := f.actions.GrantIdentityPolicyBinding(ctx, &policypb.GrantIdentityPolicyBindingRequest{
			IdentityUid: uid, PolicySets: []string{name}, ExpiresAt: expires,
		})
		if err != nil {
			t.Fatal(err)
		}
		return created.GetBinding()
	}
	permanent := grant(subject, setName, nil)
	expires := timestamppb.New(time.Now().Add(time.Hour).Truncate(time.Microsecond))
	expiring := grant(subject, secondName, expires)
	grant(subject, setName, timestamppb.New(time.Now().Add(-time.Hour)))
	grant(other, setName, nil)
	// The watch's identity_uid selector excludes all-identities bindings too.
	if _, err := f.provider.CreatePolicyBinding(ctx, &policypb.CreatePolicyBindingRequest{
		Name: "test-global-binding",
		Spec: &resourcepb.PolicyBindingSpec{
			Subject:       &resourcepb.Subject{Selector: &resourcepb.Subject_AllIdentities{AllIdentities: true}},
			PolicySetRefs: []*resourcepb.SetReference{{Uid: set.GetPolicySet().GetIdentity().GetUid()}},
		},
	}); err != nil {
		t.Fatal(err)
	}

	service, err := New(policyNS, nil, nil, nil, nil, f.store)
	if err != nil {
		t.Fatal(err)
	}
	methods, err := service.Methods()
	if err != nil {
		t.Fatal(err)
	}
	methods, err = methods.WithServiceDelegation(auth.ActionMethods(&policypb.PolicyService_ServiceDesc),
		[]auth.ServiceDelegator{{SPIFFEID: peertls.ActionsURI}}, service)
	if err != nil {
		t.Fatal(err)
	}
	server := grpcmethods.ServeTLS(t, peertls.PolicyControllerURI, methods, func(server *grpc.Server) {
		policypb.RegisterPolicyServiceServer(server, service)
	}, peertls.ActionsURI)
	client := policypb.NewPolicyServiceClient(grpcmethods.AsCaller(server, peertls.ActionsURI))
	asOther := grpcmethods.WithActionDelegation(t, ctx, auth.Identity{UID: other})

	for i, reader := range []struct {
		client policypb.PolicyServiceClient
		ctx    context.Context
	}{{f.operator, ctx}, {client, asOther}} {
		request := &policypb.ListPolicyBindingsRequest{IdentityUid: subject, PageSize: 1}
		seen := map[string]*policypb.PolicyBinding{}
		for page := range 2 {
			result, err := reader.client.ListPolicyBindings(reader.ctx, request)
			if err != nil || len(result.GetBindings()) != 1 {
				t.Fatalf("reader %d page %d = %v, %v", i, page, result, err)
			}
			binding := result.GetBindings()[0]
			name := binding.GetIdentity().GetName()
			seen[name] = binding
			if (page == 0 && result.GetNextAfterName() != name) || (page == 1 && result.GetNextAfterName() != "") {
				t.Fatalf("reader %d page %d cursor = %q", i, page, result.GetNextAfterName())
			}
			request.AfterName = result.GetNextAfterName()
			refs := binding.GetSpec().GetPolicySetRefs()
			wantUID := set.GetPolicySet().GetIdentity().GetUid()
			if name == expiring.GetIdentity().GetName() {
				wantUID = second.GetPolicySet().GetIdentity().GetUid()
			}
			if len(refs) != 1 || refs[0].GetUid() != wantUID {
				t.Fatalf("reader %d PolicySet refs = %v", i, refs)
			}
		}
		if got := seen[permanent.GetIdentity().GetName()]; got == nil || got.GetSpec().GetExpiresAt() != nil {
			t.Fatalf("reader %d permanent grant = %v", i, got)
		}
		if got := seen[expiring.GetIdentity().GetName()].GetSpec().GetExpiresAt(); !proto.Equal(got, expires) {
			t.Fatalf("reader %d expires_at = %v, want %v", i, got, expires)
		}
	}
	_, err = f.operator.ListPolicyBindings(ctx, &policypb.ListPolicyBindingsRequest{IdentityUid: uuid.NewString()})
	wantCode(t, "missing Identity", err, codes.NotFound)
}

func TestListPolicyBindingsRequestRules(t *testing.T) {
	const uid = "de3988e4-2a31-42e2-8116-cfab29d9b0bf"
	for _, tc := range []struct {
		name, uid, cursor string
		wantInvalid       bool
	}{
		{"first page", uid, "", false},
		{"next page", uid, "test-grant.example", false},
		{"missing UID", "", "", true},
		{"invalid UID", "test-invalid-uid", "", true},
		{"zero UID", uuid.Nil.String(), "", true},
		{"noncanonical UID", strings.ToUpper(uid), "", true},
		{"invalid cursor", uid, "not-a..binding", true},
		{"oversize cursor", uid, strings.Repeat("a", 254), true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			request := &policypb.ListPolicyBindingsRequest{IdentityUid: tc.uid, AfterName: tc.cursor}
			err := protovalidate.Validate(request)
			var invalid *protovalidate.ValidationError
			if tc.wantInvalid && !errors.As(err, &invalid) || !tc.wantInvalid && err != nil {
				t.Fatalf("ListPolicyBindings request validation = %v; want invalid: %t", err, tc.wantInvalid)
			}
		})
	}
}

func TestCredentialCatalogPublishesDefinitionsAndFencesWrites(t *testing.T) {
	f := openPolicyFixture(t)
	ctx := testContext(t)
	stream, err := f.proxy.WatchEgressCredentials(ctx, &policypb.WatchEgressCredentialsRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if frame, err := stream.Recv(); err != nil || frame.GetCaughtUp() == nil {
		t.Fatalf("starting snapshot: %v, %v", frame, err)
	}
	spec := testBearerCredentialSpec()
	invalid := proto.CloneOf(spec)
	invalid.Targets[0].Method = "not-a-method"
	_, err = f.provider.CreateEgressCredential(ctx, &policypb.CreateEgressCredentialRequest{Name: "example", Spec: invalid})
	wantCode(t, "invalid presentation", err, codes.InvalidArgument)
	req := &policypb.CreateEgressCredentialRequest{Name: "example", Spec: spec, IdempotencyKey: "declaration"}
	_, err = f.proxy.CreateEgressCredential(ctx, req)
	wantCode(t, "proxy cannot write definitions", err, codes.PermissionDenied)
	created, err := f.provider.CreateEgressCredential(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	uid := created.GetRecord().GetIdentity().GetUid()
	if frame, err := stream.Recv(); err != nil || !proto.Equal(frame.GetUpsert().GetSpec(), spec) {
		t.Fatalf("definition stream did not publish the exact reference and presentation: %v", err)
	}
	got, err := f.provider.GetEgressCredential(ctx, &policypb.GetEgressCredentialRequest{Name: req.Name, CreateIdempotencyKey: req.IdempotencyKey})
	if err != nil || got.GetRecord().GetIdentity().GetUid() != uid {
		t.Fatalf("keyed Get did not recover the record: %v", err)
	}
	update := &policypb.UpdateEgressCredentialRequest{Name: req.Name, RecordUid: uuid.NewString(), Spec: spec}
	_, err = f.provider.UpdateEgressCredential(ctx, update)
	wantCode(t, "foreign UID update", err, codes.Aborted)
	del := &policypb.DeleteEgressCredentialRequest{Name: req.Name, RecordUid: uid}
	if _, err := f.provider.DeleteEgressCredential(ctx, del); err != nil {
		t.Fatal(err)
	}
	if frame, err := stream.Recv(); err != nil || frame.GetRemoved().GetUid() != uid {
		t.Fatalf("removal was not published: %v", err)
	}
}

func testBearerCredentialSpec() *policypb.EgressCredentialSpec {
	return &policypb.EgressCredentialSpec{
		Description: "test bearer",
		Source: &policypb.EgressCredentialSpec_Source{Source: &policypb.EgressCredentialSpec_Source_SecretRef{
			SecretRef: &policypb.EgressCredentialSpec_Source_SecretKeyRef{Name: "test", Key: "token"},
		}},
		Targets: []*policypb.EgressCredentialSpec_Target{{Header: "Authorization", Method: "schemeToken", Scheme: "Bearer"}},
	}
}

func TestPolicySetCredentialPinsSurviveReplacementAndUpdates(t *testing.T) {
	f := openPolicyFixture(t)
	ctx := testContext(t)
	createCredential := func(name string) string {
		t.Helper()
		created, err := f.provider.CreateEgressCredential(ctx, &policypb.CreateEgressCredentialRequest{
			Name: name, Spec: testBearerCredentialSpec(),
		})
		if err != nil {
			t.Fatal(err)
		}
		return created.GetRecord().GetIdentity().GetUid()
	}
	original := createCredential("test-credential")
	later := createCredential("test-later")
	request := &policypb.CreatePolicySetRequest{
		Name: "test-credential-policy", IdempotencyKey: "test-key",
		Spec: &resourcepb.PolicySetSpec{Grants: []*resourcepb.Grant{
			{Permission: &resourcepb.Grant_Http{Http: &resourcepb.HttpAccess{Hosts: []string{"test.example"}, CredentialRef: &resourcepb.CredentialRef{Uid: original}}}},
			{Permission: &resourcepb.Grant_Http{Http: &resourcepb.HttpAccess{Hosts: []string{"later.example"}, CredentialRef: &resourcepb.CredentialRef{Uid: later}}}},
		}},
	}
	checkPins := func(set *policypb.PolicySet, credential, later string) {
		t.Helper()
		rules := set.GetSpec().GetGrants()
		if len(rules) != 2 || rules[0].GetHttp().GetCredentialRef().GetUid() != credential || rules[1].GetHttp().GetCredentialRef().GetUid() != later {
			t.Fatalf("stored rules = %v, want credential UIDs %s and %s", rules, credential, later)
		}
	}
	created, err := f.provider.CreatePolicySet(ctx, request)
	if err != nil {
		t.Fatal(err)
	}
	checkPins(created.GetPolicySet(), original, later)
	if _, err := f.provider.DeleteEgressCredential(ctx, &policypb.DeleteEgressCredentialRequest{Name: "test-credential", RecordUid: original}); err != nil {
		t.Fatal(err)
	}
	successor := createCredential("test-credential")
	retried, err := f.provider.CreatePolicySet(ctx, request)
	if err != nil {
		t.Fatal(err)
	}
	policyUID := created.GetPolicySet().GetIdentity().GetUid()
	if retried.GetPolicySet().GetIdentity().GetUid() != policyUID {
		t.Fatalf("keyed retry created another PolicySet: %v", retried)
	}
	checkPins(retried.GetPolicySet(), original, later)

	update := &policypb.UpdatePolicySetRequest{Name: request.Name, RecordUid: policyUID, Spec: proto.CloneOf(request.Spec)}
	update.Spec.Grants[0].GetHttp().Paths = []string{"/changed"}
	changed, err := f.provider.UpdatePolicySet(ctx, update)
	if err != nil {
		t.Fatal(err)
	}
	checkPins(changed.GetPolicySet(), original, later)
	update.Spec.Grants[0].GetHttp().CredentialRef = &resourcepb.CredentialRef{}
	_, err = f.provider.UpdatePolicySet(ctx, update)
	wantCode(t, "an empty reference cannot adopt a replacement", err, codes.InvalidArgument)

	update.Spec.Grants[0].GetHttp().CredentialRef.Uid = successor
	changed, err = f.provider.UpdatePolicySet(ctx, update)
	if err != nil {
		t.Fatal(err)
	}
	checkPins(changed.GetPolicySet(), successor, later)
	update.Spec.Grants[0].GetHttp().CredentialRef.Uid = original
	_, err = f.provider.UpdatePolicySet(ctx, update)
	wantCode(t, "an explicit stale credential UID cannot rebind a rule", err, codes.FailedPrecondition)
}

func TestBindingEgressDiagnosticsWatchTracksSetChanges(t *testing.T) {
	f := openPolicyFixture(t)
	ctx := testContext(t)
	subject, err := f.operator.CreateIdentity(ctx, &policypb.CreateIdentityRequest{Name: "agent", Description: "bound"})
	if err != nil {
		t.Fatal(err)
	}
	createSet := func(name string, spec *resourcepb.PolicySetSpec) *policypb.PolicySet {
		t.Helper()
		got, err := f.provider.CreatePolicySet(ctx, &policypb.CreatePolicySetRequest{Name: name, Spec: spec})
		if err != nil {
			t.Fatal(err)
		}
		return got.GetPolicySet()
	}
	good := createSet("good", &resourcepb.PolicySetSpec{Grants: []*resourcepb.Grant{
		{Permission: &resourcepb.Grant_Session{Session: &resourcepb.SessionAccess{
			Operations: []resourcepb.SessionAccess_Operation{resourcepb.SessionAccess_OPERATION_CREATE}, TargetIdentity: &resourcepb.SessionIdentity{Self: true},
		}}},
		{Permission: &resourcepb.Grant_Http{Http: &resourcepb.HttpAccess{Hosts: []string{"allowed.example.org"}}}},
	}})
	db, err := f.provider.CreateEgressCredential(ctx, &policypb.CreateEgressCredentialRequest{Name: "db-reader", Spec: testBearerCredentialSpec()})
	if err != nil {
		t.Fatal(err)
	}
	postgres := createSet("postgres", &resourcepb.PolicySetSpec{Grants: []*resourcepb.Grant{
		{Permission: &resourcepb.Grant_Postgres{Postgres: &resourcepb.PostgresAccess{CredentialRef: &resourcepb.CredentialRef{Uid: db.GetRecord().GetIdentity().GetUid()}, Endpoint: &resourcepb.PostgresRule{
			Host: "db.example.org", Port: 5432, Username: "app_reader", Databases: []string{"app"},
		}}}},
	}})
	// Invalid historical records still need diagnostics, even though Create now refuses them.
	bad := newRecord(identitystore.Set, "bad", &recordspb.PolicySet{Generation: 1, Spec: &resourcepb.PolicySetSpec{Grants: []*resourcepb.Grant{
		{Permission: &resourcepb.Grant_Http{Http: &resourcepb.HttpAccess{Hosts: []string{"not-allowed.example.org"}}}},
		{Permission: &resourcepb.Grant_Http{Http: &resourcepb.HttpAccess{Hosts: []string{strings.Repeat("x", 257)}}}},
	}}})
	seedPolicy(t, f.store, &bad)
	created, err := f.provider.CreatePolicyBinding(ctx, &policypb.CreatePolicyBindingRequest{
		Name: "mixed", Spec: &resourcepb.PolicyBindingSpec{
			Subject: &resourcepb.Subject{Selector: &resourcepb.Subject_Identity{Identity: &resourcepb.IdentityRef{Uid: subject.GetIdentity().GetIdentity().GetUid()}}}, PolicySetRefs: []*resourcepb.SetReference{{Uid: good.GetIdentity().GetUid()}, {Uid: postgres.GetIdentity().GetUid()}, {Uid: bad.UID.String()}},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	proxy, err := f.proxy.WatchPolicyBindings(ctx, &policypb.WatchPolicyBindingsRequest{
		Selector: &policypb.WatchPolicyBindingsRequest_EveryBinding{EveryBinding: true},
	})
	if err != nil {
		t.Fatal(err)
	}
	if frame, err := proxy.Recv(); err != nil || !proto.Equal(frame.GetUpsert(), created.GetBinding()) {
		t.Fatalf("proxy still receives the undecorated binding: %v, %v", frame, err)
	}
	operator, err := f.operator.WatchPolicyBindings(ctx, &policypb.WatchPolicyBindingsRequest{
		Selector:                 &policypb.WatchPolicyBindingsRequest_IdentityUid{IdentityUid: subject.GetIdentity().GetIdentity().GetUid()},
		IncludeEgressDiagnostics: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	frame, err := operator.Recv()
	if err != nil {
		t.Fatal(err)
	}
	before := frame.GetUpsert()
	if before == nil {
		t.Fatalf("diagnostics opening = %v", frame)
	}
	details := before.GetEgressDiagnostics()
	if len(details.GetInvalidSets()) != 1 || details.GetInvalidSets()[0].GetIdentity().GetName() != "bad" ||
		!strings.Contains(details.GetInvalidSets()[0].GetReason(), "longer than") {
		t.Fatalf("invalid set diagnostics = %v", details)
	}
	resolved := details.GetResolvedSets()
	if len(resolved) != 2 || !proto.Equal(resolved[0].GetIdentity(), good.GetIdentity()) ||
		resolved[0].GetGeneration() != good.GetGeneration() || !slices.Equal(resolved[0].GetRuleIndices(), []uint32{1}) ||
		!proto.Equal(resolved[1].GetIdentity(), postgres.GetIdentity()) ||
		resolved[1].GetGeneration() != postgres.GetGeneration() || !slices.Equal(resolved[1].GetRuleIndices(), []uint32{0}) {
		t.Fatalf("exact resolved rules, including PostgreSQL = %v", resolved)
	}
	if frame, err := operator.Recv(); err != nil || frame.GetCaughtUp() == nil {
		t.Fatalf("diagnostics snapshot marker = %v, %v", frame, err)
	}
	// Fix a live set in place to force diagnostics to refresh without editing the binding.
	if _, err := f.provider.UpdatePolicySet(ctx, &policypb.UpdatePolicySetRequest{Name: "bad", RecordUid: bad.UID.String(), Spec: egressPolicySpec("restored.example.org")}); err != nil {
		t.Fatal(err)
	}
	frame, err = operator.Recv()
	if err != nil {
		t.Fatal(err)
	}
	after := frame.GetUpsert()
	details = after.GetEgressDiagnostics()
	if !proto.Equal(before.GetIdentity(), after.GetIdentity()) || before.GetGeneration() != after.GetGeneration() ||
		before.GetResourceVersion() != after.GetResourceVersion() ||
		details == nil || len(details.GetInvalidSets()) != 0 || len(details.GetResolvedSets()) != 3 {
		t.Fatalf("set-only update should refresh diagnostics without editing the binding: before=%v after=%v", before, after)
	}
}

func TestEditCannotRepairMissingPinsByName(t *testing.T) {
	f := openPolicyFixture(t)
	err := f.store.PolicyTransaction(t.Context(), func(tx *identitystore.PolicyTx) error {
		binding := &resourcepb.PolicyBindingSpec{Subject: &resourcepb.Subject{Selector: &resourcepb.Subject_Identity{Identity: &resourcepb.IdentityRef{}}}}
		if err := pinBinding(tx, binding); status.Code(err) != codes.InvalidArgument {
			t.Fatalf("missing subject pin: %v", err)
		}
		binding = &resourcepb.PolicyBindingSpec{PolicySetRefs: []*resourcepb.SetReference{{}}}
		if err := pinBinding(tx, binding); status.Code(err) != codes.InvalidArgument {
			t.Fatalf("missing set pin: %v", err)
		}
		set := &resourcepb.PolicySetSpec{Grants: []*resourcepb.Grant{{Permission: &resourcepb.Grant_Http{Http: &resourcepb.HttpAccess{CredentialRef: &resourcepb.CredentialRef{}}}}}}
		if err := tx.CheckPolicySetCredentials(set, proto.CloneOf(set)); !errors.Is(err, identitystore.ErrCredentialReference) {
			t.Fatalf("missing credential pin: %v", err)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestBindingPreservesPinsThroughRetryAndUpdate(t *testing.T) {
	f := openPolicyFixture(t)
	ctx := testContext(t)
	subject, err := f.operator.CreateIdentity(ctx, &policypb.CreateIdentityRequest{Name: "agent", Description: "test subject"})
	if err != nil {
		t.Fatal(err)
	}
	createSet := func(name string) string {
		t.Helper()
		set, err := f.provider.CreatePolicySet(ctx, &policypb.CreatePolicySetRequest{Name: name, Spec: egressPolicySpec("example.org")})
		if err != nil {
			t.Fatal(err)
		}
		return set.GetPolicySet().GetIdentity().GetUid()
	}
	first := createSet("base")
	uidOnly := &policypb.CreatePolicyBindingRequest{Name: "direct", Spec: &resourcepb.PolicyBindingSpec{
		Subject:       &resourcepb.Subject{Selector: &resourcepb.Subject_Identity{Identity: &resourcepb.IdentityRef{Uid: subject.GetIdentity().GetIdentity().GetUid()}}},
		PolicySetRefs: []*resourcepb.SetReference{{Uid: first}, {Uid: createSet("other")}},
	}}
	direct, err := f.provider.CreatePolicyBinding(ctx, uidOnly)
	if err != nil || !proto.Equal(direct.GetBinding().GetSpec(), uidOnly.Spec) {
		t.Fatalf("UID-only binding: %v, %v", direct, err)
	}
	update := &policypb.UpdatePolicyBindingRequest{Name: uidOnly.Name, RecordUid: direct.GetBinding().GetIdentity().GetUid(), Spec: proto.CloneOf(uidOnly.Spec)}
	update.Spec.Subject.GetIdentity().ProtoReflect().SetUnknown([]byte{0x0a, 1, 'x'}) // retired IdentityRef.name
	_, err = f.provider.UpdatePolicyBinding(ctx, update)
	wantCode(t, "retired subject name alongside a valid UID", err, codes.InvalidArgument)
	update.Spec.Subject.GetIdentity().ProtoReflect().SetUnknown(nil)
	update.Spec.PolicySetRefs[1].ProtoReflect().SetUnknown([]byte{0x0a, 1, 'x'})
	_, err = f.provider.UpdatePolicyBinding(ctx, update)
	wantCode(t, "retired set name alongside a valid UID", err, codes.InvalidArgument)
	update.Spec.PolicySetRefs[1].ProtoReflect().SetUnknown(nil)
	if _, err := f.provider.UpdatePolicyBinding(ctx, update); err != nil {
		t.Fatalf("explicit pins: %v", err)
	}
	update.Spec.PolicySetRefs[1].Uid = ""
	_, err = f.provider.UpdatePolicyBinding(ctx, update)
	wantCode(t, "cannot infer a set pin", err, codes.InvalidArgument)
	update.Spec.PolicySetRefs[1].Uid = direct.GetBinding().GetSpec().GetPolicySetRefs()[1].Uid
	uidOnly.Name = "unknown"
	uidOnly.Spec.PolicySetRefs[0].Uid = uuid.NewString()
	_, err = f.provider.CreatePolicyBinding(ctx, uidOnly)
	wantCode(t, "unknown PolicySet UID", err, codes.NotFound)
	request := &policypb.CreatePolicyBindingRequest{Name: "binding", IdempotencyKey: "one", Spec: &resourcepb.PolicyBindingSpec{
		Subject: &resourcepb.Subject{Selector: &resourcepb.Subject_Identity{Identity: &resourcepb.IdentityRef{Uid: subject.GetIdentity().GetIdentity().GetUid()}}}, PolicySetRefs: []*resourcepb.SetReference{{Uid: first}, {}},
	}}
	_, err = f.provider.CreatePolicyBinding(ctx, request)
	wantCode(t, "missing set has no UID", err, codes.InvalidArgument)
	extra := createSet("missing")
	request.Spec.PolicySetRefs[1].Uid = extra
	check := func(binding *policypb.PolicyBinding, expected string) {
		t.Helper()
		refs := binding.GetSpec().GetPolicySetRefs()
		if len(refs) != 2 || refs[0].Uid != expected || refs[1].Uid != extra {
			t.Fatalf("direct refs: %v", refs)
		}
		if binding.GetSpec().GetSubject().GetIdentity().GetUid() != subject.GetIdentity().GetIdentity().GetUid() {
			t.Fatalf("binding lost UID references: %v", binding)
		}
	}
	created, err := f.provider.CreatePolicyBinding(ctx, request)
	if err != nil {
		t.Fatal(err)
	}
	check(created.GetBinding(), first)
	record, err := f.store.Policy(ctx, identitystore.Binding, request.Name)
	if err != nil {
		t.Fatal(err)
	}
	stored, ok := record.Proto.(*recordspb.PolicyBinding)
	if !ok {
		t.Fatalf("stored binding record is %T", record.Proto)
	}
	check(&policypb.PolicyBinding{Spec: stored.GetSpec()}, first)
	replayed, err := f.provider.CreatePolicyBinding(ctx, request)
	if err != nil {
		t.Fatal(err)
	}
	check(replayed.GetBinding(), first)
	edit := &policypb.UpdatePolicyBindingRequest{Name: request.Name, RecordUid: created.GetBinding().GetIdentity().GetUid(), Spec: proto.CloneOf(request.Spec)}
	edit.Spec.ExpiresAt = timestamppb.New(time.Now().Add(time.Hour))
	second := createSet("next")
	edit.Spec.PolicySetRefs[0].Uid = second
	rebound, err := f.provider.UpdatePolicyBinding(ctx, edit)
	if err != nil {
		t.Fatal(err)
	}
	check(rebound.GetBinding(), second)
	edit.Spec.PolicySetRefs[0].Uid = uuid.NewString()
	_, err = f.provider.UpdatePolicyBinding(ctx, edit)
	wantCode(t, "unknown set UID on edit", err, codes.NotFound)
}

func TestRetiredSetFieldsStayReserved(t *testing.T) {
	binding := (&resourcepb.PolicyBindingSpec{}).ProtoReflect().Descriptor()
	if !binding.ReservedRanges().Has(2) || !binding.ReservedRanges().Has(4) ||
		!binding.ReservedNames().Has("policy_sets") || !binding.ReservedNames().Has("policy_set_uids") {
		t.Error("the former set list and UID map fields must remain reserved")
	}
	if refs := binding.Fields().ByName("policy_set_refs"); refs == nil || refs.Number() != 5 {
		t.Error("policy_set_refs must remain field 5")
	}
	apiBinding := (&policypb.PolicyBinding{}).ProtoReflect().Descriptor()
	if !apiBinding.ReservedRanges().Has(9) || !apiBinding.ReservedNames().Has("subject_identity_uid") ||
		apiBinding.Fields().ByName("subject_identity_uid") != nil {
		t.Error("the retired subject_identity_uid RPC field number and name must remain reserved")
	}
}
