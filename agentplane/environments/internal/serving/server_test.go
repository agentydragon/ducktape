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

	"github.com/agentydragon/ducktape/agentplane/environments/environmentsconfig"
	"github.com/agentydragon/ducktape/agentplane/environments/internal/recordstore"
	recordstoretesting "github.com/agentydragon/ducktape/agentplane/environments/internal/recordstore/testing"
	"github.com/agentydragon/ducktape/agentplane/environments/internal/sandboxclaims"
	"github.com/agentydragon/ducktape/agentplane/environments/observedstate"
	"github.com/agentydragon/ducktape/agentplane/environments/testing/testscheme"
	"github.com/agentydragon/ducktape/agentplane/testing/grpcstream"
	"github.com/agentydragon/ducktape/agentplane/testing/listenertest"

	environmentruntimepb "github.com/agentydragon/ducktape/agentplane/env/runtime/control/environmentruntimepb"
	executorpb "github.com/agentydragon/ducktape/agentplane/env/runtime/execution/executorpb"
	"github.com/agentydragon/ducktape/agentplane/environments/lifecycle"
	environmentpb "github.com/agentydragon/ducktape/agentplane/environments/v1"
	harnesshostpb "github.com/agentydragon/ducktape/agentplane/harness_host/harnesshostpb"
	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	"github.com/agentydragon/ducktape/agentplane/identity/auth/delegationconfig"
	workloadgrpc "github.com/agentydragon/ducktape/agentplane/identity/auth/grpc"
	"github.com/agentydragon/ducktape/agentplane/identity/auth/listener/listenerconfig"
	workloadauthtesting "github.com/agentydragon/ducktape/agentplane/identity/auth/testing"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	"github.com/agentydragon/ducktape/agentplane/net/peertls/peertlsconfig"
	peertlstesting "github.com/agentydragon/ducktape/agentplane/net/peertls/testing"
	policyapi "github.com/agentydragon/ducktape/agentplane/policy/api/v1alpha1"
	"github.com/agentydragon/ducktape/agentplane/policy/identitycache"
	policypb "github.com/agentydragon/ducktape/agentplane/policy/v1"
	"github.com/agentydragon/ducktape/agentplane/policy_controller/testing/policyservice"
	delegationpb "github.com/agentydragon/ducktape/agentplane/proto/delegation"
	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"
	sandboxapi "github.com/agentydragon/ducktape/agentplane/sandboxes/api"
	"github.com/agentydragon/ducktape/agentplane/testing/eventually"
	"github.com/agentydragon/ducktape/agentplane/testing/grpcmethods"
	"github.com/agentydragon/ducktape/agentplane/testing/grpcserver"
	"github.com/agentydragon/ducktape/agentplane/testing/kubeapiserver"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	grpc_health_v1 "google.golang.org/grpc/health/grpc_health_v1"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/emptypb"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/healthz"
	metricsserver "sigs.k8s.io/controller-runtime/pkg/metrics/server"
)

const (
	servingTestNamespace = "environment-serving-test"
	testBearerAudience   = "environment-serving-test"
	sandboxName          = "replica-race"
	initialGeneration    = int64(8)
)

type leaderProbe struct {
	mu      sync.Mutex
	active  int
	started chan struct{}
}

func newLeaderProbe() *leaderProbe { return &leaderProbe{started: make(chan struct{}, 1)} }

func (*leaderProbe) NeedLeaderElection() bool { return true }

func (p *leaderProbe) Start(ctx context.Context) error {
	p.mu.Lock()
	p.active++
	p.mu.Unlock()
	select {
	case p.started <- struct{}{}:
	default:
	}
	<-ctx.Done()
	p.mu.Lock()
	p.active--
	p.mu.Unlock()
	return nil
}

func (p *leaderProbe) isActive() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.active != 0
}

type replica struct {
	server   *Server
	probe    *leaderProbe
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
	policyFixture := policyservice.New(t, servingTestNamespace, peertls.SandboxControllerURI)
	identityName := "delegated-owner"
	created := policyFixture.CreateIdentityAndWait(t, identityName)
	policyIdentity := created
	policySet := &policyapi.PolicySet{
		ObjectMeta: metav1.ObjectMeta{Namespace: servingTestNamespace, Name: "delegated-resume"},
		Spec: policyapi.PolicySetSpec{Rules: []policyapi.Rule{{
			Type: "environment", Operations: []string{"resume"},
			Environments: []policyapi.EnvironmentSelector{{BoundIdentity: &policyapi.BoundIdentitySelector{Self: true}}},
		}}},
	}
	policyFixture.SeedPolicies(t, policySet)
	policyBinding := &policyapi.PolicyBinding{
		ObjectMeta: metav1.ObjectMeta{Namespace: servingTestNamespace, Name: "delegated-resume"},
		Spec: policyapi.PolicyBindingSpec{
			Subject:       policyapi.Subject{Identity: &policyapi.IdentityRef{Name: identityName}},
			PolicySetRefs: policyapi.RequestedSets([]string{policySet.Name}),
		},
	}
	policyFixture.SeedPolicies(t, policyBinding)
	// Each replica holds a store of its own over the one database.
	stores, _ := recordstoretesting.Replicas(t, 2)
	sandbox := &sandboxapi.Sandbox{
		ObjectMeta: metav1.ObjectMeta{Namespace: servingTestNamespace, Name: sandboxName},
		Spec: sandboxapi.SandboxSpec{
			Template: "test-template", Running: true, WakeGeneration: initialGeneration,
			Identity: &sandboxapi.IdentityRef{Name: identityName, UID: created.UID},
		},
	}
	if err := stores[0].Create(t.Context(), sandbox); err != nil {
		t.Fatal(err)
	}
	idle := observedstate.SuspendedByIdle
	suspendedAt := initialGeneration
	sandbox.Status = sandboxapi.SandboxStatus{
		OperatingMode:             sandboxapi.OperatingModeSuspended,
		StopStage:                 observedstate.StopStageStopped,
		SuspendedBy:               &idle,
		SuspendedAtWakeGeneration: &suspendedAt,
	}
	if err := stores[0].WriteStatus(t.Context(), sandbox); err != nil {
		t.Fatal(err)
	}
	read := func() *sandboxapi.Sandbox {
		t.Helper()
		current, err := stores[0].Get(t.Context(), client.ObjectKeyFromObject(sandbox))
		if err != nil {
			t.Fatal(err)
		}
		return current
	}

	ca := peertlstesting.NewCA(t)
	serverCertificate := ca.Issue(t, peertls.SandboxControllerURI)
	runtimeProxyCertificate := ca.Issue(t, peertls.RuntimeProxyURI)
	c := &environmentsconfig.EnvironmentService{
		Rpc:              rpcListener(serverCertificate, ca.RootFile),
		PolicyNamespace:  proto.String(servingTestNamespace),
		ServiceReaders:   []string{peertls.CentralSamplerURI},
		ServiceOperators: []string{peertls.ActionsURI},
		ServiceDelegation: &delegationconfig.ServiceDelegation{
			Actors:  []*delegationconfig.ServiceDelegator{{SpiffeId: proto.String(peertls.ActionsURI)}},
			Methods: []string{environmentpb.EnvironmentService_ResumeEnvironment_FullMethodName},
		},
		RuntimeProxy: &environmentsconfig.RuntimeProxy{
			RunnerSecurity:    mutualTLS(runtimeProxyCertificate),
			Readers:           []string{peertls.AppURI},
			SessionCallers:    []string{peertls.SessionsURI},
			ControllerCallers: []string{peertls.SandboxControllerURI},
			ExecutorCallers:   []string{peertls.CentralSamplerURI},
		},
	}
	leaseDuration, renewDeadline, retryPeriod := 6*time.Second, 4*time.Second, time.Second
	startReplica := func(records *recordstore.Store) *replica {
		t.Helper()
		identities := policyFixture.View()
		server, err := New(c, servingTestNamespace, kube.Config, scheme, policyFixture.Policy(), identities, sandboxclaims.Disabled(), nil, records)
		if err != nil {
			t.Fatal(err)
		}
		manager, err := ctrl.NewManager(kube.Config, ctrl.Options{
			Scheme:  scheme,
			Metrics: metricsserver.Options{BindAddress: "0"}, HealthProbeBindAddress: "0",
			LeaderElection: true, LeaderElectionID: "environment-serving-integration",
			LeaderElectionNamespace: servingTestNamespace, LeaderElectionReleaseOnCancel: true,
			LeaseDuration: &leaseDuration, RenewDeadline: &renewDeadline, RetryPeriod: &retryPeriod,
		})
		if err != nil {
			t.Fatal(err)
		}
		probe := newLeaderProbe()
		if err := manager.Add(server); err != nil {
			t.Fatal(err)
		}
		if err := manager.Add(probe); err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithCancel(t.Context())
		r := &replica{server: server, probe: probe, cancel: cancel, done: make(chan error, 1), stopped: make(chan struct{})}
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
	security, err := (&peertls.ClientTLS{CAFile: ca.RootFile, ServerURI: peertls.SandboxControllerURI}).Credentials()
	if err != nil {
		t.Fatal(err)
	}
	bearerConnection := grpcserver.NewClient(t, first.server.Address(), grpc.WithNoProxy(), grpc.WithTransportCredentials(security))
	bearerClient := environmentpb.NewEnvironmentServiceClient(bearerConnection)
	bearerCtx := metadata.AppendToOutgoingContext(t.Context(), "authorization", "Bearer "+bearerToken)
	if _, err := bearerClient.ListEnvironments(bearerCtx, &environmentpb.ListEnvironmentsRequest{Limit: 10}); status.Code(err) != codes.Unauthenticated {
		t.Fatalf("bearer admitted: %v", err)
	}

	firstClient, firstConnection := environmentClient(t, ca, first.server)
	secondClient, secondConnection := environmentClient(t, ca, second.server)
	t.Cleanup(func() { _ = firstConnection.Close() })
	t.Cleanup(func() { _ = secondConnection.Close() })
	assertReporting(t, ca, first.server, second.server)
	assertReporterRestart(t, ca, first.server, second.server)
	assertRuntimeProxyAuthorization(t, ca, first.server)
	assertRuntimeProxyAuthorization(t, ca, second.server)
	target := &identitypb.EnvironmentTarget{Namespace: servingTestNamespace, Name: sandboxName, Uid: string(sandbox.UID)}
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
	sandbox = read()
	if !sandbox.Spec.Running || sandbox.Spec.WakeGeneration != initialGeneration+1 {
		t.Fatalf("guarded resume state running=%t generation=%d", sandbox.Spec.Running, sandbox.Spec.WakeGeneration)
	}

	staleTarget := &identitypb.EnvironmentTarget{Namespace: target.Namespace, Name: target.Name, Uid: "00000000-0000-4000-8000-000000000099"}
	callCtx, cancel := callContext(t)
	_, err = firstClient.ResumeEnvironment(callCtx, resumeRequest(staleTarget, initialGeneration))
	cancel()
	if status.Code(err) != codes.NotFound {
		t.Fatalf("stale Sandbox UID returned %v, want NotFound", err)
	}
	callCtx, cancel = callContext(t)
	stale, err := secondClient.ResumeEnvironment(callCtx, request)
	cancel()
	if err != nil || stale.GetOutcome() != environmentpb.ResumeOutcome_RESUME_OUTCOME_STATE_CHANGED || stale.GetWakeGeneration() != initialGeneration+1 {
		t.Fatalf("stale resume token = %v, %v", stale, err)
	}

	wrongServiceClient := clientFor(t, ca, first.server, peertls.SessionsURI)
	callCtx, cancel = callContext(t)
	wrongService, err := wrongServiceClient.ResumeEnvironment(callCtx, request)
	cancel()
	if status.Code(err) != codes.PermissionDenied || wrongService != nil {
		t.Fatalf("unconfigured service resume = %v, %v; want PermissionDenied", wrongService, err)
	}
	callCtx, cancel = callContext(t)
	wrongMethod, err := firstClient.GetEnvironment(callCtx, &environmentpb.GetEnvironmentRequest{EnvironmentUid: target.GetUid()})
	cancel()
	if status.Code(err) != codes.PermissionDenied || wrongMethod != nil {
		t.Fatalf("operator read method = %v, %v; want PermissionDenied", wrongMethod, err)
	}
	sandbox = read()
	if sandbox.Spec.WakeGeneration != initialGeneration+1 {
		t.Fatalf("denied requests changed wake generation to %d", sandbox.Spec.WakeGeneration)
	}

	delegatedClient, delegatedConnection := delegatedEnvironmentClient(t, ca, second.server, policyIdentity)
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
	sandbox = read()
	if sandbox.Spec.WakeGeneration != initialGeneration+1 {
		t.Fatalf("policy failure changed wake generation to %d", sandbox.Spec.WakeGeneration)
	}
	second.server.policyHealth.RecordSuccess("policysets")
	eventually.Eventually(t, "the second replica to be ready again", func() bool { return second.server.Check(nil) == nil })
	waitForHealthStatus(t, healthClient, grpc_health_v1.HealthCheckResponse_SERVING)
	eventuallyResumeOutcome(t, delegatedClient, delegatedRequest, environmentpb.ResumeOutcome_RESUME_OUTCOME_ALREADY_RUNNING)
	policyFixture.DeleteDatabasePolicyBinding(t, policyBinding.Name)
	eventuallyRPCCode(t, delegatedClient, delegatedRequest, codes.PermissionDenied)
	sandbox = read()
	if sandbox.Spec.WakeGeneration != initialGeneration+1 {
		t.Fatalf("revoked delegated grant changed wake generation to %d", sandbox.Spec.WakeGeneration)
	}

	var leaderIndex int
	select {
	case <-first.probe.started:
		leaderIndex = 0
	case <-second.probe.started:
		leaderIndex = 1
	case <-time.After(10 * time.Second):
		t.Fatal("neither controller-runtime manager acquired the test Lease")
	}
	if first.probe.isActive() == second.probe.isActive() {
		t.Fatalf("leader-election runnables active: first=%t second=%t", first.probe.isActive(), second.probe.isActive())
	}
	leader, standby := first, second
	standbyClient := secondClient
	if leaderIndex == 1 {
		leader, standby = second, first
		standbyClient = firstClient
	}
	watchClient := clientFor(t, ca, leader.server, peertls.CentralSamplerURI)
	watchCtx, watchCancel := context.WithTimeout(t.Context(), 30*time.Second)
	t.Cleanup(watchCancel)
	watch, err := watchClient.WatchEnvironments(watchCtx, &emptypb.Empty{})
	if err != nil {
		t.Fatalf("start leader inventory watch: %v", err)
	}
	grpcstream.Snapshot(t, watch)
	stopReplica(leader)
	if leader.server.proxy.health.Available() {
		t.Fatal("stopped leader retained a ready Runtime proxy inventory")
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
			t.Fatal("leader inventory stream remained open after bounded shutdown")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("leader inventory stream did not close after bounded shutdown")
	}
	select {
	case <-standby.probe.started:
	case <-time.After(10 * time.Second):
		t.Fatal("standby manager did not acquire the Lease after leader cancellation")
	}
	if standby.server.Check(nil) != nil {
		t.Fatal("standby listener stopped during leader takeover")
	}
	if !standby.server.proxy.health.Available() {
		t.Fatal("standby Runtime proxy inventory did not remain ready during leader takeover")
	}
	callCtx, cancel = callContext(t)
	resumed, err := standbyClient.ResumeEnvironment(callCtx, resumeRequest(target, initialGeneration+1))
	cancel()
	if err != nil || resumed.GetOutcome() != environmentpb.ResumeOutcome_RESUME_OUTCOME_ALREADY_RUNNING {
		t.Fatalf("standby resume after takeover = %v, %v", resumed, err)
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
	if _, complete := frame.GetFrame().(*policypb.WatchIdentitiesResponse_SnapshotComplete); complete {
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
		t, servingTestNamespace, peertls.SandboxControllerURI, peertls.SandboxControllerURI, []string{servingTestNamespace},
	)
	workload := workloadauthtesting.NewWorkload(t, kube, policyFixture, servingTestNamespace, "identity-readiness")
	rows, db := recordstoretesting.Listening(t)
	recordstoretesting.Record(t, db, &sandboxapi.Sandbox{
		ObjectMeta: workload.Sandbox,
		Spec: sandboxapi.SandboxSpec{
			Template: "test-template", Running: true, Identity: &sandboxapi.IdentityRef{Name: workload.Identity.Name, UID: workload.Identity.UID},
		},
		Status: sandboxapi.SandboxStatus{
			RunnerCredential: &sandboxapi.RunnerCredential{Kind: sandboxapi.RunnerCredentialKindPod, PodUID: workload.Principal.PodUID},
			Incarnation:      &sandboxapi.Incarnation{Name: workload.Principal.PodName, UID: workload.Principal.PodUID},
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
	serverCertificate := ca.Issue(t, peertls.SandboxControllerURI)
	server, err := New(&environmentsconfig.EnvironmentService{
		Rpc: rpcListener(serverCertificate, ca.RootFile), PolicyNamespace: proto.String(servingTestNamespace),
	}, servingTestNamespace, kube.Config, scheme, delayedPolicy, identities, sandboxclaims.Disabled(), nil, rows)
	if err != nil {
		t.Fatal(err)
	}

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

	eventually.Eventually(t, "the EnvironmentService listener to start", func() bool { return server.Address() != "" })
	connection := clientConnection(t, ca, server, workload.URI)
	t.Cleanup(func() { _ = connection.Close() })
	client := environmentpb.NewEnvironmentServiceClient(connection)
	target := &identitypb.EnvironmentTarget{
		Namespace: servingTestNamespace, Name: workload.Sandbox.Name, Uid: string(workload.Sandbox.UID),
	}
	call := func() error {
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()
		descriptor, err := client.GetEnvironment(ctx, &environmentpb.GetEnvironmentRequest{EnvironmentUid: target.GetUid()})
		if err == nil && (descriptor.GetUid() != target.GetUid() ||
			descriptor.GetKubernetesDiagnostics().GetPod().GetUid() != workload.Principal.PodUID) {
			t.Fatalf("workload lookup returned a different Sandbox or Pod: %v", descriptor)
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

func environmentClient(t *testing.T, ca *peertlstesting.CA, server *Server) (environmentpb.EnvironmentServiceClient, *grpc.ClientConn) {
	t.Helper()
	connection := clientConnection(t, ca, server, peertls.ActionsURI)
	return environmentpb.NewEnvironmentServiceClient(connection), connection
}

func clientFor(t *testing.T, ca *peertlstesting.CA, server *Server, serviceID string) environmentpb.EnvironmentServiceClient {
	t.Helper()
	connection := clientConnection(t, ca, server, serviceID)
	t.Cleanup(func() { _ = connection.Close() })
	return environmentpb.NewEnvironmentServiceClient(connection)
}

func clientConnection(t *testing.T, ca *peertlstesting.CA, server *Server, serviceID string) *grpc.ClientConn {
	t.Helper()
	files := ca.Issue(t, serviceID)
	tlsConfig, err := files.ClientTLSConfig(peertls.SandboxControllerURI)
	if err != nil {
		t.Fatal(err)
	}
	connection, err := grpc.NewClient(server.Address(), grpc.WithNoProxy(), grpc.WithTransportCredentials(credentials.NewTLS(tlsConfig)))
	if err != nil {
		t.Fatal(err)
	}
	return connection
}

func assertReporting(t *testing.T, ca *peertlstesting.CA, server, reader *Server) {
	t.Helper()
	app := clientConnection(t, ca, reader, peertls.AppURI)
	defer app.Close()
	proxy := clientConnection(t, ca, server, peertls.RuntimeProxyURI)
	defer proxy.Close()
	ctx, cancel := callContext(t)
	defer cancel()
	report := func(conn *grpc.ClientConn) error {
		stream, err := environmentpb.NewRuntimeObservationServiceClient(conn).ReportRuntimeObservations(ctx)
		if err != nil {
			return err
		}
		if err := stream.Send(&environmentpb.RuntimeReport{ReplicaId: "test-proxy", StreamGeneration: 1, Synchronized: true}); err != nil && err != io.EOF {
			return err
		}
		_, err = stream.Recv()
		return err
	}
	if err := report(app); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("App report: %v", err)
	}
	if err := report(proxy); err != nil {
		t.Fatalf("proxy report: %v", err)
	}
	page, err := environmentpb.NewEnvironmentServiceClient(app).ListRuntimeAssignments(ctx, &environmentpb.ListRuntimeAssignmentsRequest{Limit: 1})
	if err != nil {
		t.Fatal(err)
	}
	for _, g := range page.Gateways {
		if g.ReplicaId == "test-proxy" && g.SyncState == environmentpb.GatewaySyncState_GATEWAY_SYNC_STATE_SYNCHRONIZED {
			return
		}
	}
	t.Fatalf("gateway missing: %v", page.Gateways)
}

func assertRuntimeProxyAuthorization(t *testing.T, ca *peertlstesting.CA, server *Server) {
	t.Helper()
	if err := server.Check(nil); err != nil {
		t.Fatalf("EnvironmentService is not ready without a connected Runtime: %v", err)
	}
	callers := []string{
		peertls.AppURI, peertls.SessionsURI, peertls.SandboxControllerURI,
		peertls.CentralSamplerURI, peertls.ActionsURI,
	}
	connections := make(map[string]*grpc.ClientConn, len(callers))
	for _, caller := range callers {
		connections[caller] = clientConnection(t, ca, server, caller)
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
	for _, method := range grpcmethods.Of(executorpb.Executor_ServiceDesc) {
		for _, caller := range callers {
			ctx, cancel := callContext(t)
			err := method.Call(ctx, connections[caller])
			cancel()
			want := codes.PermissionDenied
			if caller == peertls.CentralSamplerURI {
				want = codes.InvalidArgument
			}
			if got := status.Code(err); got != want {
				t.Errorf("Runtime proxy %s caller %s: %v, want %s", method.Name, caller, err, want)
			}
		}
	}

	ctx, cancel := callContext(t)
	encoded, err := auth.MarshalDelegation(&delegationpb.Delegation{
		EffectiveCaller: &delegationpb.Delegation_Identity{Identity: &identitypb.Identity{Name: "delegated-owner", Uid: "test-identity-uid"}},
		Provenance: &delegationpb.Delegation_Action{Action: &delegationpb.ActionProvenance{
			RequestId: "00000000-0000-4000-8000-000000000001", ExecutionId: "00000000-0000-4000-8000-000000000002",
		}},
	})
	if err != nil {
		cancel()
		t.Fatal(err)
	}
	delegated := metadata.AppendToOutgoingContext(ctx, auth.DelegationMetadataKey, string(encoded))
	delegatedErr := grpcmethods.Method{Name: harnesshostpb.HarnessHost_CreateSession_FullMethodName}.Call(delegated, connections[peertls.SessionsURI])
	cancel()
	if status.Code(delegatedErr) != codes.PermissionDenied {
		t.Fatalf("Runtime proxy accepted delegated service authority: %v", delegatedErr)
	}

	ctx, cancel = callContext(t)
	ctx = metadata.AppendToOutgoingContext(ctx, "authorization", "Bearer ignored-token")
	bearerErr := grpcmethods.Method{Name: harnesshostpb.HarnessHost_ListSessions_FullMethodName}.Call(ctx, connections[peertls.AppURI])
	cancel()
	if status.Code(bearerErr) != codes.Unauthenticated {
		t.Fatalf("Runtime proxy accepted bearer metadata with an SVID: %v", bearerErr)
	}
}

func runtimeProxyEnvironmentCaller(method string) string {
	switch method {
	case environmentruntimepb.EnvironmentRuntime_GetStatus_FullMethodName:
		return peertls.AppURI
	case harnesshostpb.HarnessHost_RestoreHandoff_FullMethodName, harnesshostpb.HarnessHost_InspectHandoff_FullMethodName, harnesshostpb.HarnessHost_FenceSession_FullMethodName, harnesshostpb.HarnessHost_CreateSession_FullMethodName,
		harnesshostpb.HarnessHost_SubmitInput_FullMethodName,
		harnesshostpb.HarnessHost_ChangeModel_FullMethodName,
		harnesshostpb.HarnessHost_ChangeReasoningEffort_FullMethodName,
		harnesshostpb.HarnessHost_InterruptTurn_FullMethodName:
		return peertls.SessionsURI
	case environmentruntimepb.EnvironmentRuntime_Quiesce_FullMethodName,
		environmentruntimepb.EnvironmentRuntime_PrepareSuspend_FullMethodName,
		environmentruntimepb.EnvironmentRuntime_ResumeAdmission_FullMethodName:
		return peertls.SandboxControllerURI
	case environmentruntimepb.EnvironmentRuntime_WatchState_FullMethodName:
		return ""
	default:
		panic("unclassified Runtime proxy method: " + method)
	}
}

func delegatedEnvironmentClient(
	t *testing.T,
	ca *peertlstesting.CA,
	server *Server,
	identity auth.Identity,
) (environmentpb.EnvironmentServiceClient, *grpc.ClientConn) {
	t.Helper()
	transport := ca.IssueClientTLS(t, peertls.ActionsURI, peertls.SandboxControllerURI)
	envelope := &delegationpb.Delegation{
		EffectiveCaller: &delegationpb.Delegation_Identity{Identity: &identitypb.Identity{Name: identity.Name, Uid: string(identity.UID)}},
		Provenance: &delegationpb.Delegation_Action{Action: &delegationpb.ActionProvenance{
			RequestId:   "00000000-0000-4000-8000-000000000001",
			ExecutionId: "00000000-0000-4000-8000-000000000002",
		}},
	}
	connection, err := workloadgrpc.DialDelegated(server.Address(), 10*time.Second, transport, workloadgrpc.ClientInterceptors{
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
	for _, uri := range []string{peertls.RuntimeProxyURI, peertls.SandboxControllerURI, peertls.GatewayURI} {
		t.Run(uri, func(t *testing.T) {
			leaf := ca.Issue(t, uri)
			err := validateRuntimeProxyCredentials(peertls.SecurityFromConfig(mutualTLS(leaf)))
			if (err == nil) != (uri == peertls.RuntimeProxyURI) {
				t.Fatalf("Runtime proxy credentials %s: %v", uri, err)
			}
		})
	}
}

// rpcListener serves the EnvironmentService RPC port on loopback with certificate's SVID, admitting SVIDs from root.
func rpcListener(certificate peertls.Config, root string) *listenerconfig.Listener {
	return &listenerconfig.Listener{
		ListenAddress: proto.String("127.0.0.1:0"),
		Tls:           &listenerconfig.TLS{CertFile: proto.String(certificate.CertFile), KeyFile: proto.String(certificate.KeyFile)},
		Auth:          []*listenerconfig.Auth{{Mode: proto.String("spiffe"), CaFile: proto.String(root)}},
	}
}

func mutualTLS(certificate peertls.Config) *peertlsconfig.Security {
	return &peertlsconfig.Security{Mode: proto.String("mtls"), Tls: &peertlsconfig.TLS{
		CertFile: proto.String(certificate.CertFile), KeyFile: proto.String(certificate.KeyFile), CaFile: proto.String(certificate.CAFile),
	}}
}

func assertReporterRestart(t *testing.T, ca *peertlstesting.CA, first, second *Server) {
	t.Helper()
	ctx, cancel := callContext(t)
	defer cancel()
	type reportStream = grpc.BidiStreamingClient[environmentpb.RuntimeReport, emptypb.Empty]
	open := func(server *Server) reportStream {
		t.Helper()
		conn := clientConnection(t, ca, server, peertls.RuntimeProxyURI)
		t.Cleanup(func() { conn.Close() })
		stream, err := environmentpb.NewRuntimeObservationServiceClient(conn).ReportRuntimeObservations(ctx)
		if err != nil {
			t.Fatal(err)
		}
		return stream
	}
	send := func(stream reportStream, frame *environmentpb.RuntimeReport, want codes.Code) {
		t.Helper()
		if err := stream.Send(frame); err != nil && err != io.EOF {
			t.Fatal(err)
		}
		if _, err := stream.Recv(); status.Code(err) != want {
			t.Fatalf("report %v: %v, want %v", frame, err, want)
		}
	}
	old := open(first)
	previous := &environmentpb.RuntimeReport{ReplicaId: "restart", Version: "old", StreamGeneration: 1}
	send(old, previous, codes.OK)
	replacement := open(second)
	current := &environmentpb.RuntimeReport{ReplicaId: "restart", Version: "new", StreamGeneration: 2, Synchronized: true}
	send(replacement, current, codes.OK)
	// Neither a delayed heartbeat nor a new stream replaying the old generation
	// may overwrite or disconnect the replacement on the other server.
	send(old, previous, codes.Aborted)
	send(open(first), previous, codes.Aborted)
	app := clientConnection(t, ca, first, peertls.AppURI)
	defer app.Close()
	check := func(state environmentpb.GatewaySyncState) {
		t.Helper()
		page, err := environmentpb.NewEnvironmentServiceClient(app).ListRuntimeAssignments(ctx, &environmentpb.ListRuntimeAssignmentsRequest{Limit: 1})
		if err != nil {
			t.Fatal(err)
		}
		for _, g := range page.Gateways {
			if g.ReplicaId == current.ReplicaId {
				if g.Version != current.Version || g.SyncState != state {
					t.Fatalf("replacement: %v, want %v", g, state)
				}
				return
			}
		}
		t.Fatalf("missing replacement: %v", page.Gateways)
	}
	check(environmentpb.GatewaySyncState_GATEWAY_SYNC_STATE_SYNCHRONIZED)
	send(replacement, current, codes.OK)
	send(replacement, &environmentpb.RuntimeReport{ReplicaId: "other", StreamGeneration: 2}, codes.InvalidArgument)
	check(environmentpb.GatewaySyncState_GATEWAY_SYNC_STATE_STALE)
}
