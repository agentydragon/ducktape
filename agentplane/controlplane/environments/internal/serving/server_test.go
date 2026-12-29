package serving

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/api/environmentpb"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/client/observedstate"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/environmentapi"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/environmentsconfig"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/environmentclaims"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/recordstore"
	recordstoretesting "github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/recordstore/testing"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/lifecycle"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/testing/testscheme"
	"github.com/agentydragon/ducktape/agentplane/env/api/environmentruntimepb"
	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	"github.com/agentydragon/ducktape/agentplane/identity/auth/delegationconfig"
	workloadgrpc "github.com/agentydragon/ducktape/agentplane/identity/auth/grpc"
	workloadauthtesting "github.com/agentydragon/ducktape/agentplane/identity/auth/testing"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	"github.com/agentydragon/ducktape/agentplane/net/peertls/peertlsconfig"
	peertlstesting "github.com/agentydragon/ducktape/agentplane/net/peertls/testing"
	"github.com/agentydragon/ducktape/agentplane/policy/api/policypb"
	resourcepb "github.com/agentydragon/ducktape/agentplane/policy/api/resourcev1"
	"github.com/agentydragon/ducktape/agentplane/policy/client/identitycache"
	"github.com/agentydragon/ducktape/agentplane/policy/testing/policyservice"
	"github.com/agentydragon/ducktape/agentplane/policy/testing/policyspec"
	delegationpb "github.com/agentydragon/ducktape/agentplane/proto/delegation"
	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"
	"github.com/agentydragon/ducktape/agentplane/testing/channeltest"
	"github.com/agentydragon/ducktape/agentplane/testing/eventually"
	"github.com/agentydragon/ducktape/agentplane/testing/grpcmethods"
	"github.com/agentydragon/ducktape/agentplane/testing/grpcserver"
	"github.com/agentydragon/ducktape/agentplane/testing/grpcstream"
	"github.com/agentydragon/ducktape/agentplane/testing/kubeapiserver"
	"github.com/agentydragon/ducktape/agentplane/testing/listenertest"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	grpc_health_v1 "google.golang.org/grpc/health/grpc_health_v1"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/durationpb"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/healthz"
	metricsserver "sigs.k8s.io/controller-runtime/pkg/metrics/server"
)

const (
	servingTestNamespace = "environment-serving-test"
	testBearerAudience   = "environment-serving-test"
	environmentName      = "replica-race"
	initialGeneration    = int64(8)
)

type replica struct {
	server   *Server
	address  string
	cancel   context.CancelFunc
	done     chan error
	stopOnce sync.Once
	stopped  chan struct{}
	stopErr  error
}

func TestMain(m *testing.M) {
	os.Exit(recordstoretesting.RunTests(func() int { return policyservice.RunTests(m.Run) }))
}

func TestEveryReplicaServesAndFencesConcurrentResume(t *testing.T) {
	kube := kubeapiserver.StartForTest(t)
	if _, err := kube.Clientset.CoreV1().Namespaces().Create(t.Context(), &corev1.Namespace{
		ObjectMeta: metav1.ObjectMeta{Name: servingTestNamespace},
	}, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}

	scheme := testscheme.New(t)
	policyFixture := policyservice.New(t, servingTestNamespace, peertls.EnvironmentControllerURI)
	identityName := "delegated-owner"
	created := policyFixture.CreateIdentityAndWait(t, identityName)
	policyIdentity := created
	policySet := &policypb.PolicySet{
		Identity: &policypb.PolicyResourceIdentity{Namespace: servingTestNamespace, Name: "delegated-resume"},
		Spec:     &resourcepb.PolicySetSpec{Grants: []*resourcepb.Grant{{Permission: &resourcepb.Grant_Environment{Environment: &resourcepb.EnvironmentAccess{Operations: []resourcepb.EnvironmentAccess_Operation{resourcepb.EnvironmentAccess_OPERATION_RESUME}, Environments: []*resourcepb.EnvironmentSelector{{BoundIdentity: &resourcepb.BoundIdentitySelector{Self: true}}}}}}}},
	}
	policyFixture.SeedPolicies(t, policySet)
	policyBinding := &policypb.PolicyBinding{
		Identity: &policypb.PolicyResourceIdentity{Namespace: servingTestNamespace, Name: "delegated-resume"},
		Spec: &resourcepb.PolicyBindingSpec{
			Subject:       &resourcepb.Subject{Selector: &resourcepb.Subject_Identity{Identity: &resourcepb.IdentityRef{Name: identityName}}},
			PolicySetRefs: policyspec.RequestedSets(policySet.GetIdentity().GetName()),
		},
	}
	policyFixture.SeedPolicies(t, policyBinding)
	// Each replica holds a store of its own over the one database.
	stores, db := recordstoretesting.Replicas(t, 2)
	environment := &environmentapi.Environment{
		Namespace: servingTestNamespace, Name: environmentName, Generation: 1, CreationTimestamp: metav1.Now(),
		Spec: environmentapi.EnvironmentSpec{
			Running: true, WakeGeneration: initialGeneration,
			Identity: &environmentapi.IdentityRef{Name: identityName, UID: created.UID},
		},
	}
	recordstoretesting.Record(t, db, environment)
	idle := observedstate.SuspendedByIdle
	suspendedAt := initialGeneration
	environment.Status = environmentapi.EnvironmentStatus{
		OperatingMode:             environmentapi.OperatingModeSuspended,
		StopStage:                 observedstate.StopStageStopped,
		SuspendedBy:               &idle,
		SuspendedAtWakeGeneration: &suspendedAt,
	}
	if err := stores[0].WriteStatus(t.Context(), environment); err != nil {
		t.Fatal(err)
	}
	read := func() *environmentapi.Environment {
		t.Helper()
		current, err := stores[0].Get(t.Context(), environment.Key())
		if err != nil {
			t.Fatal(err)
		}
		return current
	}

	ca := peertlstesting.NewCA(t)
	serverCertificate := ca.Issue(t, peertls.EnvironmentControllerURI)
	runtimeProxyCertificate := ca.Issue(t, peertls.RuntimeProxyURI)
	c := &environmentsconfig.EnvironmentService{
		EnvironmentOwnershipDuration: &durationpb.Duration{Seconds: 120},
		EnvironmentWriterTimeout:     &durationpb.Duration{Seconds: 45},
		MinimumIdleSuspendAfter:      &durationpb.Duration{Seconds: 60},
		PolicyNamespace:              proto.String(servingTestNamespace),
		ServiceGrants: map[string]*environmentsconfig.ServiceGrant{
			peertls.CentralSamplerURI: {Roles: []environmentsconfig.ServiceGrant_Role{environmentsconfig.ServiceGrant_READER}},
			peertls.ActionsURI:        {Roles: []environmentsconfig.ServiceGrant_Role{environmentsconfig.ServiceGrant_RESUMER}},
		},
		ServiceDelegation: &delegationconfig.ServiceDelegation{
			Actors:  []*delegationconfig.ServiceDelegator{{SpiffeId: proto.String(peertls.ActionsURI)}},
			Methods: []string{environmentpb.EnvironmentService_ResumeEnvironment_FullMethodName},
		},
		RuntimeProxy: &environmentsconfig.RuntimeProxy{
			RunnerSecurity:    mutualTLS(runtimeProxyCertificate),
			Readers:           []string{peertls.AppURI},
			ControllerCallers: []string{peertls.EnvironmentControllerURI},
		},
	}
	startReplica := func(records *recordstore.Store) *replica {
		t.Helper()
		identities := policyFixture.View()
		server, err := New(c, servingTestNamespace, kube.Config, scheme, policyFixture.Policy(), identities, environmentclaims.Disabled(), nil, records, nil)
		if err != nil {
			t.Fatal(err)
		}
		manager, err := ctrl.NewManager(kube.Config, ctrl.Options{
			Scheme:  scheme,
			Metrics: metricsserver.Options{BindAddress: "0"}, HealthProbeBindAddress: "0",
		})
		if err != nil {
			t.Fatal(err)
		}
		if err := manager.Add(server); err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithCancel(t.Context())
		r := &replica{
			server: server, address: serveAPI(t, server, serverCertificate, ca.RootFile),
			cancel: cancel, done: make(chan error, 1), stopped: make(chan struct{}),
		}
		go func() { r.done <- manager.Start(ctx) }()
		return r
	}
	first, second := startReplica(stores[0]), startReplica(stores[1])
	stopReplica := func(r *replica) {
		t.Helper()
		r.stopOnce.Do(func() {
			r.cancel()
			select {
			case r.stopErr = <-r.done:
			case <-time.After(10 * time.Second):
				r.stopErr = errors.New("serving manager did not stop within 10 seconds")
			}
			close(r.stopped)
		})
		<-r.stopped
		if r.stopErr != nil {
			t.Errorf("stop serving manager: %v", r.stopErr)
		}
	}
	t.Cleanup(func() { stopReplica(first) })
	t.Cleanup(func() { stopReplica(second) })
	eventually.Eventually(t, "the first replica to be ready", func() bool { return first.server.Check(nil) == nil })
	eventually.Eventually(t, "the second replica to be ready", func() bool { return second.server.Check(nil) == nil })

	// A valid Kubernetes service-account bearer still gets no EnvironmentService admission.
	bearerToken, err := kube.WorkloadToken(t.Context(), auth.Account{Namespace: servingTestNamespace, Name: "bearer-only"}, testBearerAudience)
	if err != nil {
		t.Fatal(err)
	}
	security, err := (&peertls.ClientTLS{CAFile: ca.RootFile, ServerURI: peertls.EnvironmentControllerURI}).Credentials()
	if err != nil {
		t.Fatal(err)
	}
	bearerConnection := grpcserver.NewClient(t, first.address, grpc.WithNoProxy(), grpc.WithTransportCredentials(security))
	bearerClient := environmentpb.NewEnvironmentServiceClient(bearerConnection)
	bearerCtx := metadata.AppendToOutgoingContext(t.Context(), "authorization", "Bearer "+bearerToken)
	if _, err := bearerClient.ListEnvironments(bearerCtx, &environmentpb.ListEnvironmentsRequest{Limit: 10}); status.Code(err) != codes.Unauthenticated {
		t.Fatalf("bearer admitted: %v", err)
	}

	firstClient, firstConnection := environmentClient(t, ca, first.address)
	secondClient, secondConnection := environmentClient(t, ca, second.address)
	t.Cleanup(func() { _ = firstConnection.Close() })
	t.Cleanup(func() { _ = secondConnection.Close() })
	assertRuntimeProxyAuthorization(t, ca, first.server, first.address)
	assertRuntimeProxyAuthorization(t, ca, second.server, second.address)
	target := &identitypb.EnvironmentTarget{Namespace: servingTestNamespace, Name: environmentName, Uid: string(environment.UID)}
	request := resumeRequest(target, initialGeneration)

	// The same guarded intent through both replicas may advance only one generation.
	start := make(chan struct{})
	type result struct {
		response *environmentpb.ResumeEnvironmentResponse
		err      error
	}
	results := make(chan result, 2)
	for _, rpc := range []environmentpb.EnvironmentServiceClient{firstClient, secondClient} {
		go func(rpc environmentpb.EnvironmentServiceClient) {
			<-start
			ctx, cancel := callContext(t)
			defer cancel()
			response, err := rpc.ResumeEnvironment(ctx, request)
			results <- result{response: response, err: err}
		}(rpc)
	}
	close(start)
	requested, changed := 0, 0
	for range 2 {
		got := <-results
		if got.err != nil {
			t.Fatalf("concurrent resume failed: %v", got.err)
		}
		switch got.response.GetOutcome() {
		case environmentpb.ResumeOutcome_RESUME_OUTCOME_REQUESTED:
			requested++
		case environmentpb.ResumeOutcome_RESUME_OUTCOME_STATE_CHANGED:
			changed++
		default:
			t.Fatalf("concurrent resume outcome = %v", got.response.GetOutcome())
		}
	}
	if requested != 1 || changed != 1 {
		t.Fatalf("concurrent resume outcomes requested=%d state_changed=%d", requested, changed)
	}
	environment = read()
	if !environment.Spec.Running || environment.Spec.WakeGeneration != initialGeneration+1 {
		t.Fatalf("guarded resume state running=%t generation=%d", environment.Spec.Running, environment.Spec.WakeGeneration)
	}

	staleTarget := &identitypb.EnvironmentTarget{Namespace: target.Namespace, Name: target.Name, Uid: "00000000-0000-4000-8000-000000000099"}
	callCtx, cancel := callContext(t)
	_, err = firstClient.ResumeEnvironment(callCtx, resumeRequest(staleTarget, initialGeneration))
	cancel()
	if status.Code(err) != codes.NotFound {
		t.Fatalf("stale Environment UID returned %v, want NotFound", err)
	}
	callCtx, cancel = callContext(t)
	stale, err := secondClient.ResumeEnvironment(callCtx, request)
	cancel()
	if err != nil || stale.GetOutcome() != environmentpb.ResumeOutcome_RESUME_OUTCOME_STATE_CHANGED || stale.GetWakeGeneration() != initialGeneration+1 {
		t.Fatalf("stale resume token = %v, %v", stale, err)
	}

	wrongServiceClient := clientFor(t, ca, first.address, peertls.SessionsURI)
	callCtx, cancel = callContext(t)
	wrongService, err := wrongServiceClient.ResumeEnvironment(callCtx, request)
	cancel()
	if status.Code(err) != codes.PermissionDenied || wrongService != nil {
		t.Fatalf("unconfigured service resume = %v, %v; want PermissionDenied", wrongService, err)
	}
	callCtx, cancel = callContext(t)
	wrongMethodResponse, err := firstClient.GetEnvironment(callCtx, &environmentpb.GetEnvironmentRequest{EnvironmentUid: target.GetUid()})
	wrongMethod := wrongMethodResponse.GetEnvironment()
	cancel()
	if status.Code(err) != codes.PermissionDenied || wrongMethod != nil {
		t.Fatalf("operator read method = %v, %v; want PermissionDenied", wrongMethod, err)
	}
	environment = read()
	if environment.Spec.WakeGeneration != initialGeneration+1 {
		t.Fatalf("denied requests changed wake generation to %d", environment.Spec.WakeGeneration)
	}

	delegatedClient, delegatedConnection := delegatedEnvironmentClient(t, ca, second.address, policyIdentity)
	t.Cleanup(func() { _ = delegatedConnection.Close() })
	delegatedRequest := resumeRequest(target, initialGeneration+1)
	eventuallyResumeOutcome(t, delegatedClient, delegatedRequest, environmentpb.ResumeOutcome_RESUME_OUTCOME_ALREADY_RUNNING)

	// The readiness check and delegated authorization both follow the replica-local policy watch health.
	second.server.policyHealth.RecordFailure("policysets", errors.New("injected policy watch failure"))
	eventually.Eventually(t, "the second replica to report not ready", func() bool { return second.server.Check(nil) != nil })
	healthClient := grpc_health_v1.NewHealthClient(secondConnection)
	waitForHealthStatus(t, healthClient, grpc_health_v1.HealthCheckResponse_NOT_SERVING)
	callCtx, cancel = callContext(t)
	_, err = delegatedClient.ResumeEnvironment(callCtx, delegatedRequest)
	cancel()
	if status.Code(err) != codes.Unavailable {
		t.Fatalf("delegated resume during policy failure returned %v, want Unavailable", err)
	}
	environment = read()
	if environment.Spec.WakeGeneration != initialGeneration+1 {
		t.Fatalf("policy failure changed wake generation to %d", environment.Spec.WakeGeneration)
	}
	second.server.policyHealth.RecordSuccess("policysets")
	eventually.Eventually(t, "the second replica to be ready again", func() bool { return second.server.Check(nil) == nil })
	waitForHealthStatus(t, healthClient, grpc_health_v1.HealthCheckResponse_SERVING)
	eventuallyResumeOutcome(t, delegatedClient, delegatedRequest, environmentpb.ResumeOutcome_RESUME_OUTCOME_ALREADY_RUNNING)
	policyFixture.DeleteDatabasePolicyBinding(t, policyBinding.GetIdentity().GetName())
	eventuallyRPCCode(t, delegatedClient, delegatedRequest, codes.PermissionDenied)
	environment = read()
	if environment.Spec.WakeGeneration != initialGeneration+1 {
		t.Fatalf("revoked delegated grant changed wake generation to %d", environment.Spec.WakeGeneration)
	}

	watchClient := clientFor(t, ca, first.address, peertls.CentralSamplerURI)
	watchCtx, watchCancel := context.WithTimeout(t.Context(), 30*time.Second)
	t.Cleanup(watchCancel)
	watch, err := watchClient.WatchEnvironments(watchCtx, &environmentpb.WatchEnvironmentsRequest{})
	if err != nil {
		t.Fatalf("start first replica inventory watch: %v", err)
	}
	grpcstream.Opening(t, watch)
	stopReplica(first)
	if first.server.proxy.health.Available() {
		t.Fatal("stopped replica retained a ready Runtime proxy inventory")
	}
	streamDone := make(chan error, 1)
	go func() {
		for {
			_, err := watch.Recv()
			if err != nil {
				streamDone <- err
				return
			}
		}
	}()
	select {
	case err := <-streamDone:
		if err == nil {
			t.Fatal("first replica inventory stream remained open after bounded shutdown")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("first replica inventory stream did not close after bounded shutdown")
	}
	if second.server.Check(nil) != nil {
		t.Fatal("peer listener stopped when the first replica shut down")
	}
	if !second.server.proxy.health.Available() {
		t.Fatal("peer Runtime proxy inventory lost readiness on replica shutdown")
	}
	callCtx, cancel = callContext(t)
	resumed, err := secondClient.ResumeEnvironment(callCtx, resumeRequest(target, initialGeneration+1))
	cancel()
	if err != nil || resumed.GetOutcome() != environmentpb.ResumeOutcome_RESUME_OUTCOME_ALREADY_RUNNING {
		t.Fatalf("peer resume after replica shutdown = %v, %v", resumed, err)
	}
}

type delayedIdentitySnapshotPolicy struct {
	policypb.PolicyServiceClient
	held                      chan struct{}
	release                   chan struct{}
	releaseOnce               sync.Once
	heldSnapshot              sync.Once
	workloadLookupUnavailable atomic.Bool
}

func (p *delayedIdentitySnapshotPolicy) ResolveWorkloadCredential(
	ctx context.Context,
	request *policypb.ResolveWorkloadCredentialRequest,
	opts ...grpc.CallOption,
) (*policypb.ResolveWorkloadCredentialResponse, error) {
	if p.workloadLookupUnavailable.Load() {
		return nil, status.Error(codes.Unavailable, "fixture workload lookup unavailable")
	}
	return p.PolicyServiceClient.ResolveWorkloadCredential(ctx, request, opts...)
}

func (p *delayedIdentitySnapshotPolicy) WatchIdentities(
	ctx context.Context,
	request *policypb.WatchIdentitiesRequest,
	opts ...grpc.CallOption,
) (grpc.ServerStreamingClient[policypb.WatchIdentitiesResponse], error) {
	stream, err := p.PolicyServiceClient.WatchIdentities(ctx, request, opts...)
	if err != nil {
		return nil, err
	}
	return &delayedIdentitySnapshotStream{ServerStreamingClient: stream, held: p.held, release: p.release, heldSnapshot: &p.heldSnapshot}, nil
}

func (p *delayedIdentitySnapshotPolicy) releaseFirstSnapshot() {
	p.releaseOnce.Do(func() { close(p.release) })
}

type delayedIdentitySnapshotStream struct {
	grpc.ServerStreamingClient[policypb.WatchIdentitiesResponse]
	held         chan struct{}
	release      <-chan struct{}
	heldSnapshot *sync.Once
}

func (s *delayedIdentitySnapshotStream) Recv() (*policypb.WatchIdentitiesResponse, error) {
	frame, err := s.ServerStreamingClient.Recv()
	if err != nil {
		return nil, err
	}
	if _, complete := frame.GetFrame().(*policypb.WatchIdentitiesResponse_CaughtUp); complete {
		s.heldSnapshot.Do(func() {
			close(s.held)
			<-s.release
		})
	}
	return frame, nil
}

func TestIdentitySnapshotGatesReadinessProbeAndWorkloadRPC(t *testing.T) {
	kube := kubeapiserver.StartForTest(t)
	if _, err := kube.Clientset.CoreV1().Namespaces().Create(t.Context(), &corev1.Namespace{
		ObjectMeta: metav1.ObjectMeta{Name: servingTestNamespace},
	}, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}

	scheme := testscheme.New(t)
	policyFixture := policyservice.NewWithWorkloadReader(
		t, servingTestNamespace, peertls.EnvironmentControllerURI, peertls.EnvironmentControllerURI, []string{servingTestNamespace},
	)
	workload := workloadauthtesting.NewWorkload(t, kube, policyFixture, servingTestNamespace, "identity-readiness")
	rows, db := recordstoretesting.Listening(t)
	recordstoretesting.Record(t, db, &environmentapi.Environment{
		Namespace: workload.Environment.Namespace, Name: workload.Environment.Name, UID: workload.Environment.UID,
		Spec: environmentapi.EnvironmentSpec{
			Running: true, Identity: &environmentapi.IdentityRef{Name: workload.Identity.Name, UID: workload.Identity.UID},
		},
		Status: environmentapi.EnvironmentStatus{
			RunnerCredential: &environmentapi.RunnerCredential{Kind: environmentapi.RunnerCredentialKindPod, PodUID: workload.Principal.PodUID},
			Incarnation:      &environmentapi.Incarnation{Name: workload.Principal.PodName, UID: workload.Principal.PodUID},
		},
	})

	delayedPolicy := &delayedIdentitySnapshotPolicy{
		PolicyServiceClient: policyFixture.Policy(),
		held:                make(chan struct{}),
		release:             make(chan struct{}),
	}
	identities, err := identitycache.New(delayedPolicy, 300*time.Millisecond)
	if err != nil {
		t.Fatal(err)
	}
	identityCtx, stopIdentityWatch := context.WithCancel(t.Context())
	identityDone := make(chan error, 1)
	go func() { identityDone <- identities.Run(identityCtx) }()
	var stopIdentityOnce sync.Once
	stopIdentity := func() {
		stopIdentityOnce.Do(func() {
			stopIdentityWatch()
			select {
			case <-identityDone:
			case <-time.After(10 * time.Second):
				t.Error("Identity watch did not stop within 10 seconds")
			}
		})
	}
	t.Cleanup(func() {
		delayedPolicy.releaseFirstSnapshot()
		stopIdentity()
	})

	ca := peertlstesting.NewCA(t)
	serverCertificate := ca.Issue(t, peertls.EnvironmentControllerURI)
	server, err := New(&environmentsconfig.EnvironmentService{
		EnvironmentOwnershipDuration: &durationpb.Duration{Seconds: 120},
		EnvironmentWriterTimeout:     &durationpb.Duration{Seconds: 45},
		MinimumIdleSuspendAfter:      &durationpb.Duration{Seconds: 60},
		PolicyNamespace:              proto.String(servingTestNamespace),
	}, servingTestNamespace, kube.Config, scheme, delayedPolicy, identities, environmentclaims.Disabled(), nil, rows, nil)
	if err != nil {
		t.Fatal(err)
	}
	address := serveAPI(t, server, serverCertificate, ca.RootFile)

	probeListener := listenertest.Loopback(t)
	probeAddress := probeListener.Addr().String()
	if err := probeListener.Close(); err != nil {
		t.Fatal(err)
	}
	manager, err := ctrl.NewManager(kube.Config, ctrl.Options{
		Scheme: scheme, Metrics: metricsserver.Options{BindAddress: "0"}, HealthProbeBindAddress: probeAddress,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := manager.Add(server); err != nil {
		t.Fatal(err)
	}
	if err := manager.AddHealthzCheck("ping", healthz.Ping); err != nil {
		t.Fatal(err)
	}
	if err := manager.AddReadyzCheck("serving", server.Check); err != nil {
		t.Fatal(err)
	}
	managerCtx, stopManager := context.WithCancel(t.Context())
	managerDone := make(chan error, 1)
	go func() { managerDone <- manager.Start(managerCtx) }()
	t.Cleanup(func() {
		stopManager()
		select {
		case err := <-managerDone:
			if err != nil {
				t.Errorf("stop serving manager: %v", err)
			}
		case <-time.After(10 * time.Second):
			t.Error("serving manager did not stop within 10 seconds")
		}
	})

	probe := func(path string) (int, error) {
		response, err := (&http.Client{Timeout: time.Second}).Get("http://" + probeAddress + path)
		if err != nil {
			return 0, err
		}
		defer response.Body.Close()
		_, _ = io.Copy(io.Discard, response.Body)
		return response.StatusCode, nil
	}
	eventually.Eventually(t, "the first Identity snapshot to be held", func() bool {
		select {
		case <-delayedPolicy.held:
			return true
		default:
			return false
		}
	})
	eventually.Eventually(t, "the real readiness probe to reject the replica", func() bool {
		code, err := probe("/readyz")
		return err == nil && code != http.StatusOK
	})
	if code, err := probe("/healthz"); err != nil || code != http.StatusOK {
		t.Fatalf("liveness probe while Identity snapshot is withheld = %d, %v; want 200", code, err)
	}

	connection := clientConnection(t, ca, address, workload.URI)
	t.Cleanup(func() { _ = connection.Close() })
	client := environmentpb.NewEnvironmentServiceClient(connection)
	target := &identitypb.EnvironmentTarget{
		Namespace: servingTestNamespace, Name: workload.Environment.Name, Uid: string(workload.Environment.UID),
	}
	call := func() error {
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()
		descriptorResponse, err := client.GetEnvironment(ctx, &environmentpb.GetEnvironmentRequest{EnvironmentUid: target.GetUid()})
		descriptor := descriptorResponse.GetEnvironment()
		if err == nil && (descriptor.GetUid() != target.GetUid() ||
			descriptor.GetKubernetesDiagnostics().GetPod().GetUid() != workload.Principal.PodUID) {
			t.Fatalf("workload lookup returned a different Environment or Pod: %v", descriptor)
		}
		return err
	}
	if err := call(); status.Code(err) != codes.Unavailable {
		t.Fatalf("first Identity-authenticated EnvironmentService call before the snapshot = %v, want Unavailable", err)
	}

	delayedPolicy.releaseFirstSnapshot()
	eventually.Eventually(t, "the real readiness probe to admit the replica after the snapshot", func() bool {
		code, err := probe("/readyz")
		return err == nil && code == http.StatusOK
	})
	if err := call(); err != nil {
		t.Fatalf("Identity-authenticated EnvironmentService call after the snapshot: %v", err)
	}
	if code, err := probe("/healthz"); err != nil || code != http.StatusOK {
		t.Fatalf("liveness probe after the Identity snapshot = %d, %v; want 200", code, err)
	}

	// A valid native record is still present for provisioning. A lookup outage must never use it
	// as a fallback to authenticate this caller.
	delayedPolicy.workloadLookupUnavailable.Store(true)
	if err := call(); status.Code(err) != codes.Unavailable {
		t.Fatalf("workload call during the PolicyService lookup outage = %v, want Unavailable", err)
	}
	delayedPolicy.workloadLookupUnavailable.Store(false)
	if err := call(); err != nil {
		t.Fatalf("workload call after the PolicyService lookup recovered: %v", err)
	}

	// A later watch outage remains available through the configured Identity grace, then closes readiness.
	stopIdentity()
	if code, err := probe("/readyz"); err != nil || code != http.StatusOK {
		t.Fatalf("readiness during post-start Identity grace = %d, %v; want 200", code, err)
	}
	if err := call(); err != nil {
		t.Fatalf("Identity-authenticated call during post-start Identity grace: %v", err)
	}
	eventually.Eventually(t, "readiness to close after the post-start Identity grace", func() bool {
		code, err := probe("/readyz")
		return err == nil && code != http.StatusOK
	})
	if code, err := probe("/healthz"); err != nil || code != http.StatusOK {
		t.Fatalf("liveness after the post-start Identity grace = %d, %v; want 200", code, err)
	}
	if err := call(); status.Code(err) != codes.Unavailable {
		t.Fatalf("Identity-authenticated call after post-start Identity grace = %v, want Unavailable", err)
	}
}

func environmentClient(t *testing.T, ca *peertlstesting.CA, address string) (environmentpb.EnvironmentServiceClient, *grpc.ClientConn) {
	t.Helper()
	connection := clientConnection(t, ca, address, peertls.ActionsURI)
	return environmentpb.NewEnvironmentServiceClient(connection), connection
}

func clientFor(t *testing.T, ca *peertlstesting.CA, address string, serviceID string) environmentpb.EnvironmentServiceClient {
	t.Helper()
	connection := clientConnection(t, ca, address, serviceID)
	t.Cleanup(func() { _ = connection.Close() })
	return environmentpb.NewEnvironmentServiceClient(connection)
}

func clientConnection(t *testing.T, ca *peertlstesting.CA, address string, serviceID string) *grpc.ClientConn {
	t.Helper()
	files := ca.Issue(t, serviceID)
	tlsConfig, err := files.ClientTLSConfig(peertls.EnvironmentControllerURI)
	if err != nil {
		t.Fatal(err)
	}
	connection, err := grpc.NewClient(address, grpc.WithNoProxy(), grpc.WithTransportCredentials(credentials.NewTLS(tlsConfig)))
	if err != nil {
		t.Fatal(err)
	}
	return connection
}

func assertRuntimeProxyAuthorization(t *testing.T, ca *peertlstesting.CA, server *Server, address string) {
	t.Helper()
	if err := server.Check(nil); err != nil {
		t.Fatalf("EnvironmentService is not ready without a connected Runtime: %v", err)
	}
	callers := []string{
		peertls.AppURI, peertls.SessionsURI, peertls.EnvironmentControllerURI,
		peertls.CentralSamplerURI, peertls.ActionsURI,
	}
	connections := make(map[string]*grpc.ClientConn, len(callers))
	for _, caller := range callers {
		connections[caller] = clientConnection(t, ca, address, caller)
		connection := connections[caller]
		t.Cleanup(func() { _ = connection.Close() })
	}
	waitForHealthStatus(t, grpc_health_v1.NewHealthClient(connections[peertls.ActionsURI]), grpc_health_v1.HealthCheckResponse_SERVING)
	for _, method := range grpcmethods.Of(environmentruntimepb.EnvironmentRuntime_ServiceDesc) {
		allowed := runtimeProxyEnvironmentCaller(method.Name)
		for _, caller := range callers {
			ctx, cancel := callContext(t)
			err := method.Call(ctx, connections[caller])
			cancel()
			want := codes.PermissionDenied
			if caller == allowed && allowed != "" {
				want = codes.InvalidArgument
			}
			if got := status.Code(err); got != want {
				t.Errorf("Runtime proxy %s caller %s: %v, want %s", method.Name, caller, err, want)
			}
		}
	}
}

func runtimeProxyEnvironmentCaller(method string) string {
	switch method {
	case environmentruntimepb.EnvironmentRuntime_GetStatus_FullMethodName:
		return peertls.AppURI
	case environmentruntimepb.EnvironmentRuntime_Quiesce_FullMethodName:
		return peertls.EnvironmentControllerURI
	case environmentruntimepb.EnvironmentRuntime_WatchState_FullMethodName:
		return ""
	default:
		panic("unclassified Runtime proxy method: " + method)
	}
}

func delegatedEnvironmentClient(
	t *testing.T,
	ca *peertlstesting.CA,
	address string,
	identity auth.Identity,
) (environmentpb.EnvironmentServiceClient, *grpc.ClientConn) {
	t.Helper()
	transport := ca.IssueClientTLS(t, peertls.ActionsURI, peertls.EnvironmentControllerURI)
	envelope := &delegationpb.Delegation{
		EffectiveCaller: &delegationpb.Delegation_Identity{Identity: &identitypb.Identity{Name: identity.Name, Uid: string(identity.UID)}},
		Provenance: &delegationpb.Delegation_Action{Action: &delegationpb.ActionProvenance{
			RequestId:   "00000000-0000-4000-8000-000000000001",
			ExecutionId: "00000000-0000-4000-8000-000000000002",
		}},
	}
	connection, err := workloadgrpc.DialDelegated(address, 10*time.Second, transport, workloadgrpc.ClientInterceptors{
		Unary: func(ctx context.Context, method string, request, response any, connection *grpc.ClientConn, invoke grpc.UnaryInvoker, options ...grpc.CallOption) error {
			delegated, err := workloadgrpc.WithDelegation(ctx, envelope)
			if err != nil {
				return err
			}
			return invoke(delegated, method, request, response, connection, options...)
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	return environmentpb.NewEnvironmentServiceClient(connection), connection
}

func resumeRequest(target *identitypb.EnvironmentTarget, generation int64) *environmentpb.ResumeEnvironmentRequest {
	return &environmentpb.ResumeEnvironmentRequest{
		EnvironmentUid: target.GetUid(),
		ResumeToken: lifecycle.NewResumeToken(&lifecycle.Target{
			Namespace: target.GetNamespace(), Name: target.GetName(), Uid: target.GetUid(),
		}, generation),
	}
}

func waitForHealthStatus(t *testing.T, health grpc_health_v1.HealthClient, expected grpc_health_v1.HealthCheckResponse_ServingStatus) {
	t.Helper()
	eventually.Eventually(t, "gRPC health status "+expected.String(), func() bool {
		ctx, cancel := callContext(t)
		defer cancel()
		response, err := health.Check(ctx, &grpc_health_v1.HealthCheckRequest{})
		return err == nil && response.GetStatus() == expected
	})
}

func eventuallyResumeOutcome(
	t *testing.T,
	rpc environmentpb.EnvironmentServiceClient,
	request *environmentpb.ResumeEnvironmentRequest,
	expected environmentpb.ResumeOutcome,
) {
	t.Helper()
	var lastResponse *environmentpb.ResumeEnvironmentResponse
	var lastErr error
	eventually.Eventually(t, "delegated resume outcome "+expected.String(), func() bool {
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()
		lastResponse, lastErr = rpc.ResumeEnvironment(ctx, request)
		return lastErr == nil && lastResponse.GetOutcome() == expected
	}, func() string { return fmt.Sprintf("delegated resume outcome = %v, %v", lastResponse, lastErr) })
}

func eventuallyRPCCode(
	t *testing.T,
	rpc environmentpb.EnvironmentServiceClient,
	request *environmentpb.ResumeEnvironmentRequest,
	expected codes.Code,
) {
	t.Helper()
	var lastErr error
	eventually.Eventually(t, "delegated resume error code "+expected.String(), func() bool {
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()
		_, lastErr = rpc.ResumeEnvironment(ctx, request)
		return status.Code(lastErr) == expected
	}, func() string { return fmt.Sprintf("delegated resume error = %v", lastErr) })
}

func callContext(t *testing.T) (context.Context, context.CancelFunc) {
	t.Helper()
	return context.WithTimeout(t.Context(), 10*time.Second)
}

func TestRuntimeProxyRejectsBindingObserverCredentials(t *testing.T) {
	ca := peertlstesting.NewCA(t)
	for _, uri := range []string{peertls.RuntimeProxyURI, peertls.EnvironmentControllerURI} {
		t.Run(uri, func(t *testing.T) {
			leaf := ca.Issue(t, uri)
			err := validateRuntimeProxyCredentials(peertls.SecurityFromConfig(mutualTLS(leaf)))
			if (err == nil) != (uri == peertls.RuntimeProxyURI) {
				t.Fatalf("Runtime proxy credentials %s: %v", uri, err)
			}
		})
	}
}

// serveAPI hosts server's API as the Sessions listener does, on loopback with certificate's SVID, admitting SVIDs from
// root. The Dispatcher's readiness gate opens at once.
func serveAPI(t *testing.T, server *Server, certificate peertls.Config, root string) string {
	t.Helper()
	files := peertls.Config{CertFile: certificate.CertFile, KeyFile: certificate.KeyFile, CAFile: root}
	tlsConfig, err := files.WorkloadServerTLSConfigWithServices(peertls.EnvironmentControllerURI, true)
	if err != nil {
		t.Fatal(err)
	}
	transport, err := peertls.ServerCredentials(tlsConfig)
	if err != nil {
		t.Fatal(err)
	}
	api := server.API()
	methods := auth.HealthMethods()
	if err := api.AddMethods(methods); err != nil {
		t.Fatal(err)
	}
	grpcServer := grpc.NewServer(append(methods.ServerOptions(0), api.WatchOption(), grpc.Creds(transport))...)
	api.Register(grpcServer)
	health, dispatcherReady := api.SharedHealth()
	grpc_health_v1.RegisterHealthServer(grpcServer, health)
	dispatcherReady()
	return grpcserver.Serve(t, grpcServer)
}

func mutualTLS(certificate peertls.Config) *peertlsconfig.Security {
	return &peertlsconfig.Security{Transport: &peertlsconfig.Security_Mtls{Mtls: &peertlsconfig.TLS{
		CertFile: proto.String(certificate.CertFile), KeyFile: proto.String(certificate.KeyFile), CaFile: proto.String(certificate.CAFile),
	}}}
}

func TestSharedAPIRejectsOverlappingAdmissionRules(t *testing.T) {
	const method = environmentpb.EnvironmentService_ListEnvironments_FullMethodName
	api := API{methods: auth.Methods{method: {}, "/other": {}}}
	dst := auth.Methods{method: {}}
	if err := api.AddMethods(dst); err == nil || len(dst) != 1 {
		t.Fatalf("overlap must fail before changing the listener: %v, %d rules", err, len(dst))
	}
}

func TestSharedAPIAuthorizesProxyMethodsAndWaitsForTheDispatcher(t *testing.T) {
	kube := kubeapiserver.StartForTest(t)
	policy := policyservice.New(t, servingTestNamespace, peertls.EnvironmentControllerURI)
	rows, _ := recordstoretesting.Listening(t)
	server, err := New(&environmentsconfig.EnvironmentService{
		EnvironmentOwnershipDuration: &durationpb.Duration{Seconds: 120},
		EnvironmentWriterTimeout:     &durationpb.Duration{Seconds: 45},
		MinimumIdleSuspendAfter:      &durationpb.Duration{Seconds: 60},
		PolicyNamespace:              proto.String(servingTestNamespace),
		RuntimeProxy: &environmentsconfig.RuntimeProxy{
			RunnerSecurity:    mutualTLS(peertlstesting.NewCA(t).Issue(t, peertls.RuntimeProxyURI)),
			Readers:           []string{peertls.AppURI},
			ControllerCallers: []string{peertls.EnvironmentControllerURI},
		},
	}, servingTestNamespace, kube.Config, testscheme.New(t), policy.Policy(), policy.View(), environmentclaims.Disabled(), nil, rows, nil)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- server.Start(ctx) }()
	eventually.Eventually(t, "shared management API readiness", func() bool { return server.Check(nil) == nil })
	api := server.API()
	methods := auth.HealthMethods()
	if err := api.AddMethods(methods); err != nil {
		t.Fatal(err)
	}
	shared := grpcmethods.ServeTLS(t, peertls.SessionDispatcherURI, methods, api.Register, peertls.AppURI, peertls.EnvironmentControllerURI)
	for _, caller := range []string{peertls.AppURI, peertls.EnvironmentControllerURI} {
		conn := grpcmethods.AsCaller(shared, caller)
		for _, method := range grpcmethods.Of(environmentruntimepb.EnvironmentRuntime_ServiceDesc) {
			want := codes.PermissionDenied
			if caller == runtimeProxyEnvironmentCaller(method.Name) {
				want = codes.InvalidArgument
			}
			if got := status.Code(method.Call(t.Context(), conn)); got != want {
				t.Errorf("%s as %s: %s, want %s", method.Name, caller, got, want)
			}
		}
	}
	probe, dispatcherReady := api.SharedHealth()
	if probe == nil || dispatcherReady == nil {
		t.Fatal("missing shared Control Plane health probe")
	}
	wait := func(want grpc_health_v1.HealthCheckResponse_ServingStatus) {
		t.Helper()
		eventually.Eventually(t, "combined readiness "+want.String(), func() bool {
			got, err := probe.Check(t.Context(), &grpc_health_v1.HealthCheckRequest{})
			return err == nil && got.Status == want
		})
	}
	wait(grpc_health_v1.HealthCheckResponse_NOT_SERVING)
	dispatcherReady()
	wait(grpc_health_v1.HealthCheckResponse_SERVING)
	server.policyHealth.RecordFailure("policysets", errors.New("injected policy watch failure"))
	wait(grpc_health_v1.HealthCheckResponse_NOT_SERVING)
	server.policyHealth.RecordSuccess("policysets")
	wait(grpc_health_v1.HealthCheckResponse_SERVING)
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("shared API did not drain")
	}
	wait(grpc_health_v1.HealthCheckResponse_NOT_SERVING)
}

func TestEnvironmentOwnerTakeover(t *testing.T) {
	ctx := t.Context()
	rows, db := recordstoretesting.Listening(t)
	environment := &environmentapi.Environment{Name: "one", Namespace: servingTestNamespace, UID: "00000000-0000-4000-8000-00000000005a"}
	environment.Status.RuntimeAssignment = &environmentapi.RuntimeAssignment{Generation: 1, Admission: environmentapi.RuntimeDraining, IncarnationUID: "pod", AcceptedBootID: "boot", Host: "10.1.2.3", ExpectedPeerURI: "spiffe://agentplane/runtime"}
	environment.Status.QuiesceAttempt = &environmentapi.QuiesceAttempt{RunnerPodUID: "pod"}
	recordstoretesting.Record(t, db, environment)
	claim := func(holder string, want bool) {
		t.Helper()
		if ok, err := rows.ClaimController(ctx, environment, holder, 2*time.Minute); err != nil || ok != want {
			t.Fatalf("claim %s: %v %v", holder, ok, err)
		}
	}
	claim("first", true)
	a := &lifecycleAuthority{records: rows, namespace: environment.Namespace}
	f := &environmentruntimepb.LifecycleFence{Holder: "first", EnvironmentName: environment.Name, EnvironmentUid: string(environment.UID), ResourceVersion: environment.Revision, AssignmentGeneration: 1, IncarnationUid: "pod", AcceptedBootId: "boot", Operation: environmentruntimepb.LifecycleFence_OPERATION_QUIESCE}
	check := func(want codes.Code) {
		t.Helper()
		if _, err := a.Check(ctx, &environmentruntimepb.LifecycleAuthorityServiceCheckRequest{Fence: f}); status.Code(err) != want {
			t.Fatalf("check %s: %v, want %s", f.Holder, err, want)
		}
	}
	claim("second", false)
	claim("first", true)
	check(codes.OK)
	f.EnvironmentName = "different"
	check(codes.FailedPrecondition)
	f.EnvironmentName = ""
	check(codes.OK)
	if _, err := db.ExecContext(ctx, "UPDATE sandbox_record SET controller_until=now() WHERE uid=$1", environment.UID); err != nil {
		t.Fatal(err)
	}
	check(codes.FailedPrecondition)
	claim("second", true)
	check(codes.FailedPrecondition)
	f.ResourceVersion = environment.Revision
	check(codes.FailedPrecondition)
	f.Holder = "second"
	check(codes.OK)

	// A delayed shutdown must not release the new claim.
	if err := rows.ReleaseController(ctx, "first"); err != nil {
		t.Fatal(err)
	}
	check(codes.OK)
	changed, stop, err := rows.SubscribeName(environment.Key())
	if err != nil {
		t.Fatal(err)
	}
	defer stop()
	if err := rows.ReleaseController(ctx, "second"); err != nil {
		t.Fatal(err)
	}
	channeltest.ReceiveWithin(t, 5*time.Second, changed, "controller drain wakeup")
	check(codes.FailedPrecondition)
	claim("third", true)
	check(codes.FailedPrecondition)
}

func TestServiceGrantBoundaries(t *testing.T) {
	s := &environmentsconfig.EnvironmentService{ServiceGrants: map[string]*environmentsconfig.ServiceGrant{
		peertls.ActionsURI:        {Roles: []environmentsconfig.ServiceGrant_Role{environmentsconfig.ServiceGrant_WAKE_REQUESTER}},
		peertls.AppURI:            {Roles: []environmentsconfig.ServiceGrant_Role{environmentsconfig.ServiceGrant_DIRECT_CREATOR}},
		peertls.GitHubObserverURI: {Roles: []environmentsconfig.ServiceGrant_Role{environmentsconfig.ServiceGrant_DELETER}},
		peertls.SessionsURI:       {Roles: []environmentsconfig.ServiceGrant_Role{environmentsconfig.ServiceGrant_WAKE_EXECUTOR}},
	}}
	callers := serviceCallers(s)
	methods, err := callers.Methods(nil)
	if err != nil {
		t.Fatal(err)
	}
	if methods.AllowsService(environmentpb.EnvironmentService_CreateEnvironment_FullMethodName, peertls.ActionsURI) ||
		!methods.AllowsService(environmentpb.EnvironmentService_CreateEnvironment_FullMethodName, peertls.AppURI) ||
		methods.AllowsService(environmentpb.EnvironmentService_DeleteEnvironment_FullMethodName, peertls.ActionsURI) ||
		methods.AllowsService(environmentpb.EnvironmentService_DeleteEnvironment_FullMethodName, peertls.AppURI) ||
		!methods.AllowsService(environmentpb.EnvironmentService_DeleteEnvironment_FullMethodName, peertls.GitHubObserverURI) {
		t.Fatal("creation and deletion require independent grants")
	}
	if len(callers.WakeRequesters) != 1 || callers.WakeRequesters[0] != peertls.ActionsURI ||
		methods.AllowsService(environmentpb.EnvironmentService_WakeEnvironment_FullMethodName, peertls.ActionsURI) ||
		!methods.AllowsService(environmentpb.EnvironmentService_WakeEnvironment_FullMethodName, peertls.SessionsURI) {
		t.Fatal("wake eligibility and execution authority must remain distinct")
	}
}
