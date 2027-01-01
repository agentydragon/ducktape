package service_test

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/client/observedstate"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/environmentclaims"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/testing/testscheme"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/api/environmentpb"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/client/access"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/environmentapi"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/recordstore"
	recordstoretesting "github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/recordstore/testing"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/resume"
	environmentservice "github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/service"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/lifecycle"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/runtimeconfig"
	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	"github.com/agentydragon/ducktape/agentplane/policy/api/policypb"
	resourcepb "github.com/agentydragon/ducktape/agentplane/policy/api/resourcev1"
	"github.com/agentydragon/ducktape/agentplane/policy/client/identitycache"
	"github.com/agentydragon/ducktape/agentplane/policy/client/reader"
	policyservicetesting "github.com/agentydragon/ducktape/agentplane/policy/testing/policyservice"
	environmentlifecyclepb "github.com/agentydragon/ducktape/agentplane/proto/environmentlifecyclepb"
	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"
	"github.com/agentydragon/ducktape/agentplane/testing/grpcmethods"
	"github.com/google/uuid"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	clientfake "sigs.k8s.io/controller-runtime/pkg/client/fake"
)

const (
	testNamespace             = "agentplane"
	testEnvironment           = "workspace"
	testEnvironmentUID        = "00000000-0000-4000-8000-00000000000a"
	replacementEnvironmentUID = "00000000-0000-4000-8000-00000000000b"
	executionUID              = "execution-uid"
	executionIdentityName     = "workspace-identity"
	resumePolicySetUID        = "00000000-0000-4000-8000-00000000000c"
)

var environmentKey = types.NamespacedName{Namespace: testNamespace, Name: testEnvironment}

func TestMain(m *testing.M) {
	os.Exit(recordstoretesting.RunTests(func() int { return policyservicetesting.RunTests(m.Run) }))
}

// lifecycleObjects is the test Environment's row beside the ServiceAccounts objects holds.
type lifecycleObjects struct {
	objects client.WithWatch
	db      *sql.DB
	rows    *recordstore.Store
	faults  writeFaults
}

// writeFaults run before and after each Environment spec write resume makes; an error from either is the write's.
type writeFaults struct {
	before, after func(context.Context) error
}

// faultyRecords are the rows with faults around each spec write.
type faultyRecords struct {
	recordstore.Records
	faults writeFaults
}

func (r faultyRecords) WriteSpec(ctx context.Context, environment *environmentapi.Environment, change func(*environmentapi.EnvironmentSpec)) error {
	if r.faults.before != nil {
		if err := r.faults.before(ctx); err != nil {
			return err
		}
	}
	if err := r.Records.WriteSpec(ctx, environment, change); err != nil {
		return err
	}
	if r.faults.after != nil {
		return r.faults.after(ctx)
	}
	return nil
}

// records are the rows as resume reads and writes them, with every other kind from objects.
func (o lifecycleObjects) records() lifecycle.Records {
	return faultyRecords{Records: recordstore.Records{Store: o.rows}, faults: o.faults}
}

// withFaults is o with before and after, either of which may be nil, around each Environment spec write.
func (o lifecycleObjects) withFaults(before, after func(context.Context) error) lifecycleObjects {
	o.faults = writeFaults{before: before, after: after}
	return o
}

// environment is the test Environment's row.
func (o lifecycleObjects) environment(t *testing.T) *environmentapi.Environment {
	t.Helper()
	environment, err := o.rows.Get(t.Context(), environmentKey)
	if err != nil {
		t.Fatal(err)
	}
	return environment
}

// environmentConflict is the Conflict a write over a changed Environment row fails with.
func environmentConflict(reason string) error {
	return fmt.Errorf("%s: %w", reason, recordstore.ErrChanged)
}

type lifecycleHarness struct {
	service *resume.Manager
	conn    grpc.ClientConnInterface
}

func newPolicy(t *testing.T) *policyservicetesting.Fixture {
	t.Helper()
	return policyservicetesting.New(t, testNamespace, peertls.EnvironmentControllerURI)
}

func newHarness(t *testing.T, objects lifecycleObjects, operatorServiceCallers []string) lifecycleHarness {
	return newConfiguredHarness(t, newPolicy(t), objects, operatorServiceCallers, nil, nil, false)
}

// newPolicyHarness is newHarness over a policy the test already created Identities through.
func newPolicyHarness(t *testing.T, policy *policyservicetesting.Fixture, objects lifecycleObjects, operatorServiceCallers []string) lifecycleHarness {
	return newConfiguredHarness(t, policy, objects, operatorServiceCallers, nil, nil, false)
}

func newIdentityHarness(
	t *testing.T,
	policy *policyservicetesting.Fixture,
	objects lifecycleObjects,
	operatorServiceCallers []string,
	rules *reader.Index[access.Rule],
	policyReady func() error,
) lifecycleHarness {
	return newConfiguredHarness(t, policy, objects, operatorServiceCallers, rules, policyReady, true)
}

func newConfiguredHarness(
	t *testing.T,
	policy *policyservicetesting.Fixture,
	objects lifecycleObjects,
	operatorServiceCallers []string,
	rules *reader.Index[access.Rule],
	policyReady func() error,
	identityDelegation bool,
) lifecycleHarness {
	t.Helper()
	identities := policy.View()
	service, err := resume.NewManager(lifecycle.Options{
		Namespace: testNamespace, Objects: objects.objects, Records: objects.records(), Identities: identities,
		WakeServiceCallers:     []string{peertls.GitHubObserverURI},
		OperatorServiceCallers: operatorServiceCallers,
		EnvironmentRules:       rules, PolicyReady: policyReady,
	})
	if err != nil {
		t.Fatal(err)
	}
	return lifecycleHarness{service: service, conn: serveEnvironmentService(t, objects, service, identities, identityDelegation)}
}

func serveEnvironmentService(
	t *testing.T,
	objects lifecycleObjects,
	lifecycleManager *resume.Manager,
	identities *identitycache.Cache,
	identityDelegation bool,
) grpc.ClientConnInterface {
	t.Helper()
	methods, err := environmentservice.DirectServiceMethods{
		peertls.AppURI:            {environmentpb.EnvironmentService_ResumeEnvironment_FullMethodName, environmentpb.EnvironmentService_SuspendEnvironment_FullMethodName},
		peertls.ActionsURI:        {environmentpb.EnvironmentService_ResumeEnvironment_FullMethodName, environmentpb.EnvironmentService_SuspendEnvironment_FullMethodName},
		peertls.GitHubObserverURI: {environmentpb.EnvironmentService_ResumeEnvironment_FullMethodName, environmentpb.EnvironmentService_SuspendEnvironment_FullMethodName},
	}.Methods(nil)
	if err != nil {
		t.Fatal(err)
	}
	if identityDelegation {
		methods, err = methods.WithServiceDelegation(
			[]string{environmentpb.EnvironmentService_ResumeEnvironment_FullMethodName, environmentpb.EnvironmentService_SuspendEnvironment_FullMethodName},
			[]auth.ServiceDelegator{{SPIFFEID: peertls.ActionsURI}}, identities,
		)
		if err != nil {
			t.Fatal(err)
		}
	}
	apiService, err := environmentservice.New(testNamespace, objects.objects, identities, runtimeconfig.Catalog{}, lifecycleManager, environmentservice.Options{
		Claims: environmentclaims.Disabled(), Records: objects.rows, MinimumIdleSuspendAfter: time.Minute,
	})
	if err != nil {
		t.Fatal(err)
	}
	connection := grpcmethods.ServeTLS(t, peertls.EnvironmentControllerURI, methods, func(server *grpc.Server) {
		environmentpb.RegisterEnvironmentServiceServer(server, apiService)
	}, peertls.AppURI, peertls.ActionsURI, peertls.GitHubObserverURI)
	return connection
}

func suspendedEnvironment(policy *environmentapi.ResumePolicy, running bool, by observedstate.SuspendedBy, generation int64) *environmentapi.Environment {
	environment := &environmentapi.Environment{
		Namespace: testNamespace, Name: testEnvironment, UID: types.UID(testEnvironmentUID),
		Spec: environmentapi.EnvironmentSpec{Running: running, WakeOnSend: true, ResumePolicy: policy, WakeGeneration: generation},
		Status: environmentapi.EnvironmentStatus{
			OperatingMode: environmentapi.OperatingModeSuspended,
			StopStage:     observedstate.StopStageStopped,
			SuspendedBy:   &by,
		},
	}
	if by == observedstate.SuspendedByIdle {
		environment.Status.SuspendedAtWakeGeneration = proto.Int64(generation)
	}
	return environment
}

// testObjects records environment beside its execution ServiceAccount, which has executionUID.
func testObjects(t *testing.T, environment *environmentapi.Environment, executionUID string) lifecycleObjects {
	t.Helper()
	return recordedObjects(t, environment, &corev1.ServiceAccount{ObjectMeta: metav1.ObjectMeta{
		Namespace: testNamespace, Name: testEnvironment, UID: types.UID(executionUID),
	}})
}

// recordedObjects records environment as the test Environment's row beside objects.
func recordedObjects(t *testing.T, environment *environmentapi.Environment, objects ...client.Object) lifecycleObjects {
	t.Helper()
	rows, db := recordstoretesting.Listening(t)
	recordstoretesting.Record(t, db, environment)
	return lifecycleObjects{objects: clientfake.NewClientBuilder().WithScheme(testscheme.New(t)).WithObjects(objects...).Build(), db: db, rows: rows}
}

// testIdentityObjects is testObjects with the Environment acting as the execution Identity, which the test creates
// through the PolicyService Fixture: newExecutionIdentity.
func testIdentityObjects(t *testing.T, environment *environmentapi.Environment, executionUID string) lifecycleObjects {
	t.Helper()
	environment.Spec.Identity = &environmentapi.IdentityRef{UID: pendingExecutionIdentityUID}
	return testObjects(t, environment, executionUID)
}

// pendingExecutionIdentityUID stands for the execution Identity until newExecutionIdentity creates it.
const pendingExecutionIdentityUID = "00000000-0000-4000-8000-00000000e0e0"

// newExecutionIdentity creates the execution Identity and binds its UID to the Environment if the Environment binds
// pendingExecutionIdentityUID.
func newExecutionIdentity(t *testing.T, objects lifecycleObjects) (*policyservicetesting.Fixture, auth.Identity) {
	t.Helper()
	policy := newPolicy(t)
	identity := policy.CreateIdentityAndWait(t, executionIdentityName)
	environment, err := objects.rows.Get(t.Context(), types.NamespacedName{Namespace: testNamespace, Name: testEnvironment})
	if err != nil {
		t.Fatal(err)
	}
	if ref := environment.Spec.Identity; ref != nil && ref.UID == pendingExecutionIdentityUID {
		ref.UID = identity.UID
		recordstoretesting.Record(t, objects.db, environment)
	}
	return policy, identity
}

// selfResumeRules lets the execution Identity resume the Environments bound to itself until expiresAt, or
// without expiry when it is nil.
func selfResumeRules(caller auth.Identity, expiresAt *timestamppb.Timestamp) *reader.Index[access.Rule] {
	return identityResumeRules(caller, []*resourcepb.EnvironmentSelector{{BoundIdentity: &resourcepb.BoundIdentitySelector{Self: true}}}, expiresAt)
}

func identityResumeRules(identity auth.Identity, selectors []*resourcepb.EnvironmentSelector, expiresAt *timestamppb.Timestamp) *reader.Index[access.Rule] {
	rules := access.NewIndex()
	rules.PutIdentity(identity.UID)
	rules.PutPolicySet(&policypb.PolicySet{
		Identity: &policypb.PolicyResourceIdentity{Namespace: testNamespace, Name: "resume-targets", Uid: resumePolicySetUID},
		Spec:     &resourcepb.PolicySetSpec{Grants: []*resourcepb.Grant{{Permission: &resourcepb.Grant_Environment{Environment: &resourcepb.EnvironmentAccess{Operations: []resourcepb.EnvironmentAccess_Operation{resourcepb.EnvironmentAccess_OPERATION_RESUME}, Environments: selectors}}}}},
	})
	rules.PutBinding(&policypb.PolicyBinding{
		Identity: &policypb.PolicyResourceIdentity{Namespace: testNamespace, Name: "resume-grant"},
		Spec: &resourcepb.PolicyBindingSpec{
			Subject:       &resourcepb.Subject{Selector: &resourcepb.Subject_Identity{Identity: &resourcepb.IdentityRef{Uid: identity.UID}}},
			PolicySetRefs: []*resourcepb.SetReference{{Uid: resumePolicySetUID}}, ExpiresAt: expiresAt,
		},
	})
	return rules
}

func targetHandle(uid string) *identitypb.EnvironmentTarget {
	return &identitypb.EnvironmentTarget{Namespace: testNamespace, Name: testEnvironment, Uid: uid}
}

func targetToken(uid string, generation int64) string {
	return lifecycle.NewResumeToken(&lifecycle.Target{Namespace: testNamespace, Name: testEnvironment, Uid: uid}, generation)
}

func directContext(t *testing.T, uri string) context.Context {
	t.Helper()
	return grpcmethods.Caller(t.Context(), uri)
}

func delegatedContextFor(t *testing.T, identity auth.Identity) context.Context {
	t.Helper()
	return grpcmethods.WithActionDelegation(t, grpcmethods.Caller(t.Context(), peertls.ActionsURI), identity)
}

func resumeRequest(uid string, generation int64) *environmentpb.ResumeEnvironmentRequest {
	return &environmentpb.ResumeEnvironmentRequest{EnvironmentUid: uid, ResumeToken: targetToken(uid, generation)}
}

// delegatedResume has the Actions service resume the Environment on behalf of caller.
func (h lifecycleHarness) delegatedResume(t *testing.T, caller auth.Identity, generation int64) error {
	t.Helper()
	_, err := environmentpb.NewEnvironmentServiceClient(h.conn).ResumeEnvironment(delegatedContextFor(t, caller), resumeRequest(testEnvironmentUID, generation))
	return err
}

func TestServiceWithoutOperatorRoleCannotResumeIdleSuspendedEnvironment(t *testing.T) {
	objects := testObjects(t, suspendedEnvironment(&environmentapi.ResumePolicy{AllowOwnServiceAccount: true}, true, observedstate.SuspendedByIdle, 4), executionUID)
	h := newHarness(t, objects, nil)
	response, err := environmentpb.NewEnvironmentServiceClient(h.conn).ResumeEnvironment(directContext(t, peertls.GitHubObserverURI), resumeRequest(testEnvironmentUID, 4))
	if status.Code(err) != codes.PermissionDenied || response != nil {
		t.Fatalf("non-operator service resume = %+v, %v; want PermissionDenied", response, err)
	}
	if got := objects.environment(t); !got.Spec.Running || got.Spec.WakeGeneration != 4 {
		t.Fatalf("denied non-operator service changed Environment spec = %+v", got.Spec)
	}
}

func TestIdentityGrantCanResumeForeignEnvironment(t *testing.T) {
	environment := suspendedEnvironment(&environmentapi.ResumePolicy{}, true, observedstate.SuspendedByIdle, 4)
	environment.Spec.Identity = &environmentapi.IdentityRef{UID: uuid.NewString()}
	objects := testObjects(t, environment, executionUID)
	policy, caller := newExecutionIdentity(t, objects)
	target := policy.CreateIdentityAndWait(t, "target-agent")
	environment.Spec.Identity.UID = target.UID
	recordstoretesting.Record(t, objects.db, environment)
	rules := identityResumeRules(caller, []*resourcepb.EnvironmentSelector{{Environment: &resourcepb.EnvironmentTarget{Uid: string(environment.UID)}}}, nil)
	h := newIdentityHarness(t, policy, objects, nil, rules, func() error { return nil })
	request := resumeRequest(testEnvironmentUID, 4)

	response, err := environmentpb.NewEnvironmentServiceClient(h.conn).ResumeEnvironment(
		delegatedContextFor(t, caller), request,
	)
	if err != nil || response.GetOutcome() != environmentpb.ResumeOutcome_RESUME_OUTCOME_REQUESTED ||
		response.GetEnvironmentUid() != testEnvironmentUID ||
		response.GetEligibility().GetReason() != environmentlifecyclepb.ResumeEligibilityReason_RESUME_ELIGIBILITY_REASON_ALLOWED_IDENTITY_GRANT {
		t.Fatalf("granted foreign resume = %+v, %v", response, err)
	}
}

func TestIdentityResumeHidesForeignTargetWithoutGrant(t *testing.T) {
	environment := suspendedEnvironment(&environmentapi.ResumePolicy{}, true, observedstate.SuspendedByIdle, 3)
	environment.Spec.Identity = &environmentapi.IdentityRef{UID: uuid.NewString()}
	objects := testObjects(t, environment, executionUID)
	policy, caller := newExecutionIdentity(t, objects)
	target := policy.CreateIdentityAndWait(t, "another-agent")
	environment.Spec.Identity.UID = target.UID
	recordstoretesting.Record(t, objects.db, environment)
	h := newIdentityHarness(t, policy, objects, nil, access.NewIndex(), func() error { return nil })
	err := h.delegatedResume(t, caller, 3)
	if status.Code(err) != codes.NotFound {
		t.Fatalf("ungranted foreign resume returned %v, want NotFound", err)
	}
}

func TestIdentityGrantSubjectUIDAndExpiryAreChecked(t *testing.T) {
	t.Run("stale indexed Identity UID", func(t *testing.T) {
		environment := suspendedEnvironment(&environmentapi.ResumePolicy{}, true, observedstate.SuspendedByIdle, 2)
		environment.Spec.Identity = &environmentapi.IdentityRef{UID: pendingExecutionIdentityUID}
		objects := testObjects(t, environment, executionUID)
		policy, current := newExecutionIdentity(t, objects)
		indexed := auth.Identity{Name: current.Name, UID: "old-identity-uid"}
		rules := identityResumeRules(indexed, []*resourcepb.EnvironmentSelector{{BoundIdentity: &resourcepb.BoundIdentitySelector{Self: true}}}, nil)
		h := newIdentityHarness(t, policy, objects, nil, rules, func() error { return nil })
		ctx := delegatedContextFor(t, current)
		_, err := environmentpb.NewEnvironmentServiceClient(h.conn).ResumeEnvironment(ctx, resumeRequest(testEnvironmentUID, 2))
		if status.Code(err) != codes.PermissionDenied {
			t.Fatalf("stale indexed Identity grant returned %v, want PermissionDenied", err)
		}
	})

	t.Run("expired binding", func(t *testing.T) {
		environment := suspendedEnvironment(&environmentapi.ResumePolicy{}, true, observedstate.SuspendedByIdle, 2)
		objects := testIdentityObjects(t, environment, executionUID)
		policy, caller := newExecutionIdentity(t, objects)
		rules := selfResumeRules(caller, timestamppb.New(time.Now().Add(-time.Second)))
		h := newIdentityHarness(t, policy, objects, nil, rules, func() error { return nil })
		err := h.delegatedResume(t, caller, 2)
		if status.Code(err) != codes.PermissionDenied {
			t.Fatalf("expired grant returned %v, want PermissionDenied", err)
		}
	})
}

func TestIdentityExplicitResumeAfterOperatorSuspend(t *testing.T) {
	environment := suspendedEnvironment(&environmentapi.ResumePolicy{AllowOwnServiceAccount: true}, true, observedstate.SuspendedByIdle, 6)
	objects := testIdentityObjects(t, environment, executionUID)
	policy, caller := newExecutionIdentity(t, objects)
	rules := selfResumeRules(caller, nil)
	h := newIdentityHarness(t, policy, objects, []string{peertls.AppURI}, rules, func() error { return nil })
	rpc := environmentpb.NewEnvironmentServiceClient(h.conn)
	if _, err := rpc.SuspendEnvironment(directContext(t, peertls.AppURI), &environmentpb.SuspendEnvironmentRequest{EnvironmentUid: testEnvironmentUID}); err != nil {
		t.Fatal(err)
	}
	if got := objects.environment(t); got.Spec.Running {
		t.Fatal("operator suspend did not set desired running to false")
	}
	assessment, err := h.service.AssessAutomaticWake(t.Context(), targetHandle(testEnvironmentUID),
		lifecycle.IdentityWakeCaller{Identity: &identitypb.Identity{Uid: caller.UID}})
	if err != nil || assessment.GetState() != environmentlifecyclepb.WakeState_WAKE_STATE_DENIED ||
		assessment.GetReason() != environmentlifecyclepb.WakeReason_WAKE_REASON_OPERATOR_REQUESTED_STOP {
		t.Fatalf("automatic wake on requested stop = %v, %v", assessment, err)
	}
	ctx := delegatedContextFor(t, caller)
	response, err := rpc.ResumeEnvironment(ctx, resumeRequest(testEnvironmentUID, 6))
	if err != nil || response.GetOutcome() != environmentpb.ResumeOutcome_RESUME_OUTCOME_REQUESTED ||
		response.GetEligibility().GetReason() != environmentlifecyclepb.ResumeEligibilityReason_RESUME_ELIGIBILITY_REASON_ALLOWED_IDENTITY_GRANT {
		t.Fatalf("explicit resume on requested stop = %v, %v", response, err)
	}
	if got := objects.environment(t); !got.Spec.Running || got.Spec.WakeGeneration != 7 {
		t.Fatalf("resume stored %+v", got.Spec)
	}
}

func TestIdentityWithoutResumeGrantCannotOverrideRequestedStop(t *testing.T) {
	environment := suspendedEnvironment(nil, false, observedstate.SuspendedByRequested, 6)
	objects := testIdentityObjects(t, environment, executionUID)
	policy, caller := newExecutionIdentity(t, objects)
	h := newIdentityHarness(t, policy, objects, nil, access.NewIndex(), func() error { return nil })
	err := h.delegatedResume(t, caller, 6)
	if status.Code(err) != codes.PermissionDenied || status.Convert(err).Message() != "caller is not authorized to resume this Environment" {
		t.Fatalf("resume without grant = %v; want PermissionDenied", err)
	}
	if got := objects.environment(t); got.Spec.Running || got.Spec.WakeGeneration != 6 {
		t.Fatalf("denied resume changed Environment spec: %+v", got.Spec)
	}
}

func TestIdentityResumeFailsClosedWithoutPolicyReadiness(t *testing.T) {
	environment := suspendedEnvironment(&environmentapi.ResumePolicy{}, true, observedstate.SuspendedByIdle, 6)
	objects := testIdentityObjects(t, environment, executionUID)
	policy, caller := newExecutionIdentity(t, objects)
	rules := selfResumeRules(caller, nil)
	h := newIdentityHarness(t, policy, objects, nil, rules, nil)
	err := h.delegatedResume(t, caller, 6)
	if status.Code(err) != codes.Unavailable {
		t.Fatalf("resume without policy readiness = %v; want Unavailable", err)
	}
}

func TestDelegatedActorDoesNotAuthorizeIdentityResume(t *testing.T) {
	environment := suspendedEnvironment(&environmentapi.ResumePolicy{}, true, observedstate.SuspendedByIdle, 2)
	objects := testIdentityObjects(t, environment, executionUID)
	policy, caller := newExecutionIdentity(t, objects)
	h := newIdentityHarness(t, policy, objects, []string{peertls.ActionsURI}, access.NewIndex(), func() error { return nil })
	err := h.delegatedResume(t, caller, 2)
	if status.Code(err) != codes.PermissionDenied {
		t.Fatalf("delegated actor authorization = %v; want effective Identity denial", err)
	}
}

func TestIdentityResumeRechecksPolicyAndTargetIdentityAfterConflict(t *testing.T) {
	t.Run("grant revocation", func(t *testing.T) {
		environment := suspendedEnvironment(&environmentapi.ResumePolicy{}, true, observedstate.SuspendedByIdle, 5)
		objects := testIdentityObjects(t, environment, executionUID)
		policy, caller := newExecutionIdentity(t, objects)
		rules := selfResumeRules(caller, nil)
		patches := 0
		faulty := objects.withFaults(func(context.Context) error {
			patches++
			rules.DeleteBinding("resume-grant")
			return environmentConflict("policy changed during resume")
		}, nil)
		h := newIdentityHarness(t, policy, faulty, nil, rules, func() error { return nil })
		err := h.delegatedResume(t, caller, 5)
		if status.Code(err) != codes.PermissionDenied || patches != 1 {
			t.Fatalf("revoked resume = %v after %d patches, want one attempt and denial", err, patches)
		}
	})

	t.Run("bound target Identity is deleted", func(t *testing.T) {
		environment := suspendedEnvironment(&environmentapi.ResumePolicy{}, true, observedstate.SuspendedByIdle, 5)
		environment.Spec.Identity = &environmentapi.IdentityRef{UID: uuid.NewString()}
		objects := testObjects(t, environment, executionUID)
		policy, caller := newExecutionIdentity(t, objects)
		target := policy.CreateIdentityAndWait(t, "target-agent")
		environment.Spec.Identity.UID = target.UID
		recordstoretesting.Record(t, objects.db, environment)
		rules := identityResumeRules(caller, []*resourcepb.EnvironmentSelector{{BoundIdentity: &resourcepb.BoundIdentitySelector{Uid: target.UID}}}, nil)
		patches := 0
		faulty := objects.withFaults(func(context.Context) error {
			patches++
			policy.DeleteIdentityAndWait(t, target)
			return environmentConflict("target Identity changed during resume")
		}, nil)
		h := newIdentityHarness(t, policy, faulty, nil, rules, func() error { return nil })
		err := h.delegatedResume(t, caller, 5)
		if status.Code(err) != codes.NotFound || patches != 1 {
			t.Fatalf("stale target Identity resume = %v after %d patches, want NotFound after one attempt", err, patches)
		}
	})

	t.Run("bound target is rebound", func(t *testing.T) {
		environment := suspendedEnvironment(&environmentapi.ResumePolicy{}, true, observedstate.SuspendedByIdle, 5)
		environment.Spec.Identity = &environmentapi.IdentityRef{UID: uuid.NewString()}
		objects := testObjects(t, environment, executionUID)
		policy, caller := newExecutionIdentity(t, objects)
		target := policy.CreateIdentityAndWait(t, "target-agent")
		environment.Spec.Identity.UID = target.UID
		recordstoretesting.Record(t, objects.db, environment)
		replacement := policy.CreateIdentityAndWait(t, "replacement-agent")
		rules := identityResumeRules(caller, []*resourcepb.EnvironmentSelector{{BoundIdentity: &resourcepb.BoundIdentitySelector{Uid: target.UID}}}, nil)
		patches := 0
		// The rebinding changes the row under the resume's write, which then conflicts.
		faulty := objects.withFaults(func(ctx context.Context) error {
			patches++
			current, err := objects.rows.Get(ctx, environmentKey)
			if err != nil {
				return err
			}
			current.Spec.Identity = &environmentapi.IdentityRef{UID: replacement.UID}
			return objects.rows.WriteSpec(ctx, current)
		}, nil)
		h := newIdentityHarness(t, policy, faulty, nil, rules, func() error { return nil })
		err := h.delegatedResume(t, caller, 5)
		if status.Code(err) != codes.NotFound || patches != 1 {
			t.Fatalf("rebound target resume = %v after %d patches, want NotFound after one attempt", err, patches)
		}
	})

	t.Run("caller Identity is deleted", func(t *testing.T) {
		environment := suspendedEnvironment(&environmentapi.ResumePolicy{}, true, observedstate.SuspendedByIdle, 5)
		objects := testIdentityObjects(t, environment, executionUID)
		policy, caller := newExecutionIdentity(t, objects)
		rules := selfResumeRules(caller, nil)
		patches := 0
		faulty := objects.withFaults(func(context.Context) error {
			patches++
			policy.DeleteIdentityAndWait(t, caller)
			return environmentConflict("caller Identity changed during resume")
		}, nil)
		h := newIdentityHarness(t, policy, faulty, nil, rules, func() error { return nil })
		err := h.delegatedResume(t, caller, 5)
		if status.Code(err) != codes.NotFound || patches != 1 {
			t.Fatalf("deleted caller Identity resume = %v after %d patches, want NotFound after one attempt", err, patches)
		}
	})

	t.Run("policy readiness changes", func(t *testing.T) {
		environment := suspendedEnvironment(&environmentapi.ResumePolicy{}, true, observedstate.SuspendedByIdle, 5)
		objects := testIdentityObjects(t, environment, executionUID)
		policy, caller := newExecutionIdentity(t, objects)
		rules := selfResumeRules(caller, nil)
		var policyErr error
		patches := 0
		faulty := objects.withFaults(func(context.Context) error {
			patches++
			policyErr = errors.New("policy reader became unavailable")
			return environmentConflict("Environment changed during resume")
		}, nil)
		h := newIdentityHarness(t, policy, faulty, nil, rules, func() error { return policyErr })
		err := h.delegatedResume(t, caller, 5)
		if status.Code(err) != codes.Unavailable || patches != 1 {
			t.Fatalf("unready policy retry = %v after %d patches, want Unavailable after one attempt", err, patches)
		}
	})
}

func TestDelegatedActorDoesNotInheritOperatorAuthority(t *testing.T) {
	objects := testObjects(t, suspendedEnvironment(&environmentapi.ResumePolicy{}, true, observedstate.SuspendedByIdle, 2), executionUID)
	policy, caller := newExecutionIdentity(t, objects)
	h := newPolicyHarness(t, policy, objects, []string{peertls.ActionsURI})
	err := h.delegatedResume(t, caller, 2)
	if status.Code(err) != codes.PermissionDenied {
		t.Fatalf("Identity delegation without a lifecycle grant returned %v, want PermissionDenied", err)
	}
}

func TestServiceWithoutDelegationGrantCannotDelegateTokenlessResume(t *testing.T) {
	objects := testObjects(t, suspendedEnvironment(&environmentapi.ResumePolicy{AllowOwnServiceAccount: true}, true, observedstate.SuspendedByIdle, 1), executionUID)
	policy, caller := newExecutionIdentity(t, objects)
	h := newPolicyHarness(t, policy, objects, []string{peertls.ActionsURI})
	request := &environmentpb.ResumeEnvironmentRequest{EnvironmentUid: testEnvironmentUID}
	_, err := environmentpb.NewEnvironmentServiceClient(h.conn).ResumeEnvironment(delegatedContextFor(t, caller), request)
	if status.Code(err) != codes.PermissionDenied {
		t.Fatalf("ungranted Identity delegation returned %v, want PermissionDenied", err)
	}
}

func TestIdentityCannotResumeReplacementEnvironment(t *testing.T) {
	environment := suspendedEnvironment(&environmentapi.ResumePolicy{AllowOwnServiceAccount: true}, true, observedstate.SuspendedByIdle, 1)
	environment.UID = replacementEnvironmentUID
	objects := testIdentityObjects(t, environment, executionUID)
	policy, caller := newExecutionIdentity(t, objects)
	rules := selfResumeRules(caller, nil)
	h := newIdentityHarness(t, policy, objects, nil, rules, func() error { return nil })
	err := h.delegatedResume(t, caller, 1)
	if status.Code(err) != codes.NotFound {
		t.Fatalf("replacement target returned %v, want NotFound", err)
	}
}

func TestDirectServiceOperatorCanResumeRequestedStopWithoutToken(t *testing.T) {
	objects := testObjects(t, suspendedEnvironment(&environmentapi.ResumePolicy{}, false, observedstate.SuspendedByRequested, 7), executionUID)
	h := newHarness(t, objects, []string{peertls.AppURI})
	response, err := environmentpb.NewEnvironmentServiceClient(h.conn).ResumeEnvironment(directContext(t, peertls.AppURI), &environmentpb.ResumeEnvironmentRequest{EnvironmentUid: testEnvironmentUID})
	if err != nil {
		t.Fatal(err)
	}
	if response.GetOutcome() != environmentpb.ResumeOutcome_RESUME_OUTCOME_REQUESTED || response.GetWakeGeneration() != 8 {
		t.Fatalf("operator resume response = %+v", response)
	}
	if response.GetEligibility().GetReason() != environmentlifecyclepb.ResumeEligibilityReason_RESUME_ELIGIBILITY_REASON_ALLOWED_TRUSTED_OPERATOR {
		t.Fatalf("operator was misreported as own-SA eligible: %+v", response.GetEligibility())
	}
}

func TestIncompleteCurrentGenerationIdleSuspensionIsStillStopping(t *testing.T) {
	t.Run("current generation is still stopping", func(t *testing.T) {
		environment := suspendedEnvironment(&environmentapi.ResumePolicy{}, true, observedstate.SuspendedByIdle, 4)
		environment.Status.StopStage = ""
		objects := testObjects(t, environment, executionUID)
		h := newHarness(t, objects, []string{peertls.AppURI})
		response, err := environmentpb.NewEnvironmentServiceClient(h.conn).ResumeEnvironment(
			directContext(t, peertls.AppURI), resumeRequest(testEnvironmentUID, 4),
		)
		if status.Code(err) != codes.FailedPrecondition || response != nil {
			t.Fatalf("resume before idle stop completed = %+v, %v; want FailedPrecondition", response, err)
		}
		st, ok := status.FromError(err)
		if !ok || len(st.Details()) != 1 {
			t.Fatalf("resume assessment details = %v", st.Details())
		}
		assessment, ok := st.Details()[0].(*environmentlifecyclepb.WakeAssessment)
		if !ok || assessment.GetState() != environmentlifecyclepb.WakeState_WAKE_STATE_FAILED ||
			assessment.GetReason() != environmentlifecyclepb.WakeReason_WAKE_REASON_QUIESCING || assessment.GetTargetGeneration() != 4 {
			t.Fatalf("resume assessment = %v; want failed quiescing at generation 4", st.Details()[0])
		}
		if current := objects.environment(t); !current.Spec.Running || current.Spec.WakeGeneration != 4 {
			t.Fatalf("incomplete idle resume mutated state: spec=%+v", current.Spec)
		}
	})
	t.Run("stale idle marker after an accepted wake is not blocking", func(t *testing.T) {
		environment := suspendedEnvironment(&environmentapi.ResumePolicy{}, true, observedstate.SuspendedByIdle, 4)
		environment.Spec.WakeGeneration = 5
		environment.Status.StopStage = ""
		objects := testObjects(t, environment, executionUID)
		h := newHarness(t, objects, []string{peertls.AppURI})
		response, err := environmentpb.NewEnvironmentServiceClient(h.conn).ResumeEnvironment(
			directContext(t, peertls.AppURI), resumeRequest(testEnvironmentUID, 5),
		)
		if err != nil || response.GetOutcome() != environmentpb.ResumeOutcome_RESUME_OUTCOME_ALREADY_RUNNING || response.GetWakeGeneration() != 5 {
			t.Fatalf("resume after wake generation advanced = %+v, %v; want ALREADY_RUNNING at generation 5", response, err)
		}
	})
}

func TestOldGenerationDoesNotAdvanceASecondWakeAndConcurrentConflictRereads(t *testing.T) {
	t.Run("old token is state changed", func(t *testing.T) {
		objects := testObjects(t, suspendedEnvironment(&environmentapi.ResumePolicy{AllowOwnServiceAccount: true}, true, observedstate.SuspendedByIdle, 3), executionUID)
		h := newHarness(t, objects, []string{peertls.AppURI})
		client := environmentpb.NewEnvironmentServiceClient(h.conn)
		first, err := client.ResumeEnvironment(directContext(t, peertls.AppURI), resumeRequest(testEnvironmentUID, 3))
		if err != nil || first.GetOutcome() != environmentpb.ResumeOutcome_RESUME_OUTCOME_REQUESTED || first.GetWakeGeneration() != 4 {
			t.Fatalf("first resume = %+v, %v", first, err)
		}
		second, err := client.ResumeEnvironment(directContext(t, peertls.AppURI), resumeRequest(testEnvironmentUID, 3))
		if err != nil || second.GetOutcome() != environmentpb.ResumeOutcome_RESUME_OUTCOME_STATE_CHANGED || second.GetWakeGeneration() != 4 {
			t.Fatalf("stale resume = %+v, %v", second, err)
		}
	})
	t.Run("two simultaneous requests converge on one generation", func(t *testing.T) {
		objects := testObjects(t, suspendedEnvironment(&environmentapi.ResumePolicy{AllowOwnServiceAccount: true}, true, observedstate.SuspendedByIdle, 8), executionUID)
		var mu sync.Mutex
		arrived := 0
		release := make(chan struct{})
		// Both requests have read generation 8 before either writes.
		objects = objects.withFaults(func(context.Context) error {
			mu.Lock()
			arrived++
			if arrived == 2 {
				close(release)
			}
			mu.Unlock()
			<-release
			return nil
		}, nil)
		h := newHarness(t, objects, []string{peertls.AppURI})
		client := environmentpb.NewEnvironmentServiceClient(h.conn)
		type result struct {
			response *environmentpb.ResumeEnvironmentResponse
			err      error
		}
		results := make(chan result, 2)
		for range 2 {
			go func() {
				response, err := client.ResumeEnvironment(directContext(t, peertls.AppURI), resumeRequest(testEnvironmentUID, 8))
				results <- result{response: response, err: err}
			}()
		}
		requested, changed := 0, 0
		for range 2 {
			got := <-results
			if got.err != nil {
				t.Fatalf("concurrent resume returned %v", got.err)
			}
			switch got.response.GetOutcome() {
			case environmentpb.ResumeOutcome_RESUME_OUTCOME_REQUESTED:
				requested++
			case environmentpb.ResumeOutcome_RESUME_OUTCOME_STATE_CHANGED:
				changed++
			default:
				t.Fatalf("concurrent outcome = %+v", got.response)
			}
		}
		if current := objects.environment(t); requested != 1 || changed != 1 || current.Spec.WakeGeneration != 9 {
			t.Fatalf("concurrent requests requested=%d changed=%d generation=%d", requested, changed, current.Spec.WakeGeneration)
		}
	})
	t.Run("resource version conflict retries against same token", func(t *testing.T) {
		conflicts := 0
		objects := testObjects(t, suspendedEnvironment(&environmentapi.ResumePolicy{AllowOwnServiceAccount: true}, true, observedstate.SuspendedByIdle, 5), executionUID).withFaults(func(context.Context) error {
			if conflicts == 0 {
				conflicts++
				return environmentConflict("resource version changed")
			}
			return nil
		}, nil)
		h := newHarness(t, objects, []string{peertls.AppURI})
		response, err := environmentpb.NewEnvironmentServiceClient(h.conn).ResumeEnvironment(directContext(t, peertls.AppURI), resumeRequest(testEnvironmentUID, 5))
		if err != nil || response.GetOutcome() != environmentpb.ResumeOutcome_RESUME_OUTCOME_REQUESTED || response.GetWakeGeneration() != 6 {
			t.Fatalf("resume after conflict = %+v, %v", response, err)
		}
		if conflicts != 1 {
			t.Fatalf("conflict retries=%d; want one conflict", conflicts)
		}
	})
}

func TestLostPatchReplyIsUnknownAndNeverReplayed(t *testing.T) {
	patches := 0
	objects := testObjects(t, suspendedEnvironment(&environmentapi.ResumePolicy{AllowOwnServiceAccount: true}, true, observedstate.SuspendedByIdle, 9), executionUID).withFaults(
		func(context.Context) error {
			patches++
			return nil
		},
		func(context.Context) error { return errors.New("connection closed after the write may have committed") },
	)
	h := newHarness(t, objects, []string{peertls.AppURI})
	client := environmentpb.NewEnvironmentServiceClient(h.conn)
	_, err := client.ResumeEnvironment(directContext(t, peertls.AppURI), resumeRequest(testEnvironmentUID, 9))
	if status.Code(err) != codes.Unavailable {
		t.Fatalf("lost patch reply returned %v, want Unavailable", err)
	}
	st, _ := status.FromError(err)
	wake, ok := st.Details()[0].(*environmentlifecyclepb.WakeAssessment)
	if !ok || wake.GetState() != environmentlifecyclepb.WakeState_WAKE_STATE_OUTCOME_UNKNOWN || wake.GetTargetGeneration() != 9 {
		t.Fatalf("unknown outcome details = %v", st.Details())
	}
	response, err := client.ResumeEnvironment(directContext(t, peertls.AppURI), resumeRequest(testEnvironmentUID, 9))
	if err != nil || response.GetOutcome() != environmentpb.ResumeOutcome_RESUME_OUTCOME_STATE_CHANGED {
		t.Fatalf("retry of uncertain old token = %+v, %v", response, err)
	}
	if patches != 1 {
		t.Fatalf("uncertain patch replayed %d times, want one", patches)
	}
}

func TestSameNameServiceAccountSelfWakeIsRetired(t *testing.T) {
	caller := &lifecycle.ServiceAccountIdentity{Account: &identitypb.ServiceAccount{Namespace: testNamespace, Name: testEnvironment}, Uid: executionUID}
	objects := testObjects(t, suspendedEnvironment(&environmentapi.ResumePolicy{AllowOwnServiceAccount: true}, true, observedstate.SuspendedByIdle, 1), executionUID)
	h := newHarness(t, objects, nil)
	assessment, err := h.service.AssessAutomaticWake(t.Context(), &lifecycle.Target{Namespace: testNamespace, Name: testEnvironment, Uid: testEnvironmentUID}, lifecycle.AccountWakeCaller{Account: caller})
	if err != nil || assessment.GetState() != environmentlifecyclepb.WakeState_WAKE_STATE_DENIED {
		t.Fatalf("AssessAutomaticWake = %+v, %v", assessment, err)
	}
}

func TestAutomaticWakeBrokerDoesNotOverrideRequestedStop(t *testing.T) {
	environment := suspendedEnvironment(&environmentapi.ResumePolicy{}, false, observedstate.SuspendedByRequested, 1)
	objects := testObjects(t, environment, executionUID)
	h := newHarness(t, objects, nil)
	response, err := h.service.WakeEnvironment(t.Context(), targetHandle(testEnvironmentUID), lifecycle.ServiceWakeCaller{SPIFFEID: peertls.GitHubObserverURI}, 1)
	assessment := response.GetWake()
	if err != nil || assessment.GetState() != environmentlifecyclepb.WakeState_WAKE_STATE_DENIED || assessment.GetReason() != environmentlifecyclepb.WakeReason_WAKE_REASON_OPERATOR_REQUESTED_STOP {
		t.Fatalf("broker wake of requested stop = %+v, %v", assessment, err)
	}
}

func TestWakeBrokerGrantRemainsAutomaticOnly(t *testing.T) {
	environment := suspendedEnvironment(&environmentapi.ResumePolicy{}, true, observedstate.SuspendedByIdle, 2)
	objects := testObjects(t, environment, executionUID)
	h := newHarness(t, objects, nil)
	target := &lifecycle.Target{Namespace: testNamespace, Name: testEnvironment, Uid: testEnvironmentUID}
	assessment, err := h.service.AssessAutomaticWake(t.Context(), target, lifecycle.ServiceWakeCaller{SPIFFEID: peertls.GitHubObserverURI})
	if err != nil || assessment.GetState() != environmentlifecyclepb.WakeState_WAKE_STATE_ELIGIBLE || assessment.GetReason() != environmentlifecyclepb.WakeReason_WAKE_REASON_ALLOWED_WAKE_BROKER {
		t.Fatalf("broker automatic assessment = %+v, %v", assessment, err)
	}
	_, err = environmentpb.NewEnvironmentServiceClient(h.conn).ResumeEnvironment(
		directContext(t, peertls.GitHubObserverURI), &environmentpb.ResumeEnvironmentRequest{EnvironmentUid: testEnvironmentUID},
	)
	if status.Code(err) != codes.PermissionDenied {
		t.Fatalf("automatic wake broker explicit resume returned %v, want PermissionDenied", err)
	}
}

func TestResumeTokenBindsTargetAndGeneration(t *testing.T) {
	target := &lifecycle.Target{Namespace: testNamespace, Name: testEnvironment, Uid: testEnvironmentUID}
	if lifecycle.NewResumeToken(target, 3) == lifecycle.NewResumeToken(target, 4) || lifecycle.NewResumeToken(target, 3) == lifecycle.NewResumeToken(&lifecycle.Target{Namespace: testNamespace, Name: testEnvironment, Uid: "other"}, 3) {
		t.Fatal("resume token did not bind target UID and generation")
	}
}

func TestAutomaticWakeDeletionRacesGuardedPatch(t *testing.T) {
	base := testIdentityObjects(t, suspendedEnvironment(&environmentapi.ResumePolicy{AllowOwnServiceAccount: true}, true, observedstate.SuspendedByIdle, 5), executionUID)
	policy, identity := newExecutionIdentity(t, base)
	patches := 0
	objects := base.withFaults(func(ctx context.Context) error {
		patches++
		// All policy checks have completed. The deletion request changes the row before the wake's guarded write.
		current, err := base.rows.Get(ctx, environmentKey)
		if err != nil {
			return err
		}
		return base.rows.RequestDeletion(ctx, current)
	}, nil)
	h := newPolicyHarness(t, policy, objects, nil)
	response, err := h.service.WakeEnvironment(t.Context(), targetHandle(testEnvironmentUID), lifecycle.IdentityWakeCaller{Identity: &identitypb.Identity{Name: identity.Name, Uid: identity.UID}}, 5)
	assessment := response.GetWake()
	if err != nil || assessment.GetState() != environmentlifecyclepb.WakeState_WAKE_STATE_FAILED || assessment.GetReason() != environmentlifecyclepb.WakeReason_WAKE_REASON_TARGET_CHANGED {
		t.Fatalf("wake racing deletion = %+v, %v", assessment, err)
	}
	if current := base.environment(t); current.DeletionTimestamp == nil || current.Spec.WakeGeneration != 5 || patches != 1 {
		t.Fatalf("deletion wake mutation: timestamp=%v generation=%d patches=%d", current.DeletionTimestamp, current.Spec.WakeGeneration, patches)
	}
}

// An Environment acting as an Identity wakes for that Identity's queued work under the existing
// allowOwnServiceAccount opt-in; another Identity, a replaced incarnation, an Environment acting as none
// and a disabled policy are refused.
func TestAutomaticWakeAuthorizesTheEnvironmentsOwnIdentity(t *testing.T) {
	allowOwn := &environmentapi.ResumePolicy{AllowOwnServiceAccount: true}
	target := &lifecycle.Target{Namespace: testNamespace, Name: testEnvironment, Uid: testEnvironmentUID}
	own := func(agent auth.Identity) lifecycle.IdentityWakeCaller {
		return lifecycle.IdentityWakeCaller{Identity: &identitypb.Identity{Name: agent.Name, Uid: agent.UID}}
	}
	other := func(name, uid string) func(auth.Identity) lifecycle.IdentityWakeCaller {
		return func(auth.Identity) lifecycle.IdentityWakeCaller {
			return lifecycle.IdentityWakeCaller{Identity: &identitypb.Identity{Name: name, Uid: uid}}
		}
	}
	for name, tc := range map[string]struct {
		policy *environmentapi.ResumePolicy
		named  string
		caller func(agent auth.Identity) lifecycle.IdentityWakeCaller
		state  environmentlifecyclepb.WakeState
		reason environmentlifecyclepb.WakeReason
	}{
		"own Identity":    {allowOwn, "agent", own, environmentlifecyclepb.WakeState_WAKE_STATE_ELIGIBLE, environmentlifecyclepb.WakeReason_WAKE_REASON_UNSPECIFIED},
		"policy disabled": {nil, "agent", own, environmentlifecyclepb.WakeState_WAKE_STATE_DENIED, environmentlifecyclepb.WakeReason_WAKE_REASON_RESUME_POLICY_DISABLED},
		"another Identity": {
			allowOwn,
			"agent",
			other("other",
				"other-uid"),
			environmentlifecyclepb.WakeState_WAKE_STATE_DENIED,
			environmentlifecyclepb.WakeReason_WAKE_REASON_CALLER_NOT_AUTHORIZED,
		},
		"replaced incarnation": {
			allowOwn,
			"agent",
			other("agent",
				"old-identity-uid"),
			environmentlifecyclepb.WakeState_WAKE_STATE_DENIED,
			environmentlifecyclepb.WakeReason_WAKE_REASON_CALLER_NOT_AUTHORIZED,
		},
		"Environment acts as none": {allowOwn, "", own, environmentlifecyclepb.WakeState_WAKE_STATE_DENIED, environmentlifecyclepb.WakeReason_WAKE_REASON_CALLER_NOT_AUTHORIZED},
	} {
		t.Run(name, func(t *testing.T) {
			environment := suspendedEnvironment(tc.policy, true, observedstate.SuspendedByIdle, 1)
			if tc.named != "" {
				environment.Spec.Identity = &environmentapi.IdentityRef{UID: uuid.NewString()}
			}
			objects := recordedObjects(t, environment)
			policy := newPolicy(t)
			agent := policy.CreateIdentityAndWait(t, "agent")
			if environment.Spec.Identity != nil {
				environment.Spec.Identity.UID = agent.UID
				recordstoretesting.Record(t, objects.db, environment)
			}
			h := newPolicyHarness(t, policy, objects, nil)
			caller := tc.caller(agent)
			assessment, err := h.service.AssessAutomaticWake(t.Context(), target, caller)
			if err != nil || assessment.GetState() != tc.state || assessment.GetReason() != tc.reason {
				t.Fatalf("AssessAutomaticWake = %+v, %v; want %v %v", assessment, err, tc.state, tc.reason)
			}
			response, err := h.service.WakeEnvironment(t.Context(), targetHandle(testEnvironmentUID), caller, 1)
			if err != nil {
				t.Fatal(err)
			}
			wake := response.GetWake()
			if tc.state != environmentlifecyclepb.WakeState_WAKE_STATE_ELIGIBLE {
				if wake.GetState() != tc.state || wake.GetReason() != tc.reason {
					t.Fatalf("WakeEnvironment = %+v; want the same refusal", wake)
				}
				return
			}
			if wake.GetState() != environmentlifecyclepb.WakeState_WAKE_STATE_REQUESTED || wake.GetTargetGeneration() != 2 {
				t.Fatalf("WakeEnvironment = %+v", wake)
			}
		})
	}
}

func TestAutomaticWakeRechecksWakeOnSendAfterConflict(t *testing.T) {
	base := testObjects(t, suspendedEnvironment(&environmentapi.ResumePolicy{}, true, observedstate.SuspendedByIdle, 9), executionUID)
	patches := 0
	objects := base.withFaults(func(ctx context.Context) error {
		patches++
		if patches > 1 {
			return nil
		}
		// Disable automatic wake after the broker is authorized, without advancing the generation.
		current, err := base.rows.Get(ctx, environmentKey)
		if err != nil {
			return err
		}
		current.Spec.WakeOnSend = false
		return base.rows.WriteSpec(ctx, current)
	}, nil)
	h := newHarness(t, objects, nil)
	response, err := h.service.WakeEnvironment(t.Context(), targetHandle(testEnvironmentUID), lifecycle.ServiceWakeCaller{SPIFFEID: peertls.GitHubObserverURI}, 9)
	if err != nil {
		t.Fatal(err)
	}
	wake := response.GetWake()
	if wake.GetState() != environmentlifecyclepb.WakeState_WAKE_STATE_AUTOMATIC_WAKE_DISABLED ||
		wake.GetReason() != environmentlifecyclepb.WakeReason_WAKE_REASON_RESUME_POLICY_DISABLED || wake.GetTargetGeneration() != 9 {
		t.Fatalf("wake after policy change = %+v", wake)
	}
	if current := base.environment(t); patches != 1 || current.Spec.WakeGeneration != 9 || current.Spec.WakeOnSend {
		t.Fatalf("got %d patches, generation %d, wakeOnSend %t", patches, current.Spec.WakeGeneration, current.Spec.WakeOnSend)
	}
}

func TestAutomaticWakeConflictWithExplicitResumeAdvancesOneGeneration(t *testing.T) {
	patches := 0
	var rpc environmentpb.EnvironmentServiceClient
	objects := testObjects(t, suspendedEnvironment(&environmentapi.ResumePolicy{}, true, observedstate.SuspendedByIdle, 9), executionUID).withFaults(func(context.Context) error {
		patches++
		if patches == 1 {
			// The automatic path has authorized generation 10. Let the explicit owner win before
			// its write reaches the row.
			response, err := rpc.ResumeEnvironment(directContext(t, peertls.AppURI), resumeRequest(testEnvironmentUID, 9))
			if err != nil || response.GetOutcome() != environmentpb.ResumeOutcome_RESUME_OUTCOME_REQUESTED {
				return fmt.Errorf("explicit contender = %+v, %v", response, err)
			}
		}
		return nil
	}, nil)
	h := newHarness(t, objects, []string{peertls.AppURI})
	rpc = environmentpb.NewEnvironmentServiceClient(h.conn)
	response, err := h.service.WakeEnvironment(t.Context(), targetHandle(testEnvironmentUID), lifecycle.ServiceWakeCaller{SPIFFEID: peertls.GitHubObserverURI}, 9)
	assessment := response.GetWake()
	// The explicit resume advanced the generation the automatic wake expected, so it writes nothing.
	if err != nil || assessment.GetState() != environmentlifecyclepb.WakeState_WAKE_STATE_NOT_EVALUATED ||
		assessment.GetReason() != environmentlifecyclepb.WakeReason_WAKE_REASON_TARGET_CHANGED || assessment.GetTargetGeneration() != 10 {
		t.Fatalf("automatic contender = %+v, %v", assessment, err)
	}
	if patches != 2 {
		t.Fatalf("patches=%d, want one patch per owner", patches)
	}
}

func TestAutomaticWakeLostPatchReplyIsUnknownAndNeverReplayed(t *testing.T) {
	patches := 0
	objects := testObjects(t, suspendedEnvironment(&environmentapi.ResumePolicy{}, true, observedstate.SuspendedByIdle, 9), executionUID).withFaults(
		func(context.Context) error {
			patches++
			return nil
		},
		func(context.Context) error { return errors.New("reply lost after the automatic write committed") },
	)
	h := newHarness(t, objects, nil)
	response, err := h.service.WakeEnvironment(t.Context(), targetHandle(testEnvironmentUID), lifecycle.ServiceWakeCaller{SPIFFEID: peertls.GitHubObserverURI}, 9)
	assessment := response.GetWake()
	if err != nil || assessment.GetState() != environmentlifecyclepb.WakeState_WAKE_STATE_OUTCOME_UNKNOWN || assessment.GetTargetGeneration() != 9 {
		t.Fatalf("lost automatic reply = %+v, %v", assessment, err)
	}
	if current := objects.environment(t); patches != 1 || current.Spec.WakeGeneration != 10 {
		t.Fatalf("patches=%d generation=%d, want one attempt with committed generation 10", patches, current.Spec.WakeGeneration)
	}
}
