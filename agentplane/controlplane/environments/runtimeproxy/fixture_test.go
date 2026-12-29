package runtimeproxy

import (
	"context"
	"database/sql"
	"fmt"
	"net"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/api/environmentpb"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/client/reference"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/environmentapi"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/environmentruntimeclient"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/recordstore"
	recordstoretesting "github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/recordstore/testing"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/testing/testscheme"
	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	"github.com/agentydragon/ducktape/agentplane/identity/credentials/workloadid"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	tlstest "github.com/agentydragon/ducktape/agentplane/net/peertls/testing"
	policyservicetesting "github.com/agentydragon/ducktape/agentplane/policy/testing/policyservice"
	"github.com/agentydragon/ducktape/agentplane/testing/channeltest"
	"github.com/agentydragon/ducktape/agentplane/testing/grpcmethods"
	"github.com/agentydragon/ducktape/agentplane/testing/kubeapiserver"
	"github.com/agentydragon/ducktape/agentplane/watchhealth"

	"google.golang.org/grpc"
	"google.golang.org/grpc/metadata"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

const (
	testAudience    = "test-gateway"
	testEnvironment = "test-environment-a"
	testPod         = "test-runner-pod-a"
)

var (
	// api is the API server the binary's tests share; each test's Environment is in a namespace of its own.
	api        *kubeapiserver.Server
	namespaces atomic.Int32

	dispatcherAccount = auth.Account{Namespace: "test-dispatchers", Name: "test-dispatcher"}
	appAccount        = auth.Account{Namespace: "test-apps", Name: "test-app"}
	executorAccount   = auth.Account{Namespace: "test-samplers", Name: "test-sampler"}
	controllerAccount = auth.Account{Namespace: "test-system", Name: "test-environment-controller"}
)

func serverMethods(t *testing.T, g *Server) auth.Methods {
	t.Helper()
	methods, err := g.Methods()
	if err != nil {
		t.Fatal(err)
	}
	gatewayMethods, err := (&Gateway{}).Methods()
	if err != nil {
		t.Fatal(err)
	}
	for name, rule := range gatewayMethods {
		methods[name] = rule
	}
	return methods
}

func useAPIServer(server *kubeapiserver.Server) error {
	api = server
	return nil
}

// environmentFixture is a Running Environment whose runtime Pod is Ready, in a namespace of the test's own, with
// valid legacy tokens used to verify that bearer callers are rejected. The Environment is a row of rows, which db holds.
type environmentFixture struct {
	namespace                                              string
	environment                                            *environmentapi.Environment
	pod                                                    *corev1.Pod
	objects                                                client.WithWatch
	rows                                                   *recordstore.Store
	db                                                     *sql.DB
	runtimeToken, appToken, executorToken, controllerToken string
	dispatcherToken, unboundDispatcherToken                string
	ca                                                     *tlstest.CA
	serverTLS, runtimeTLS                                  peertls.Config
}

func newEnvironmentFixture(t *testing.T) *environmentFixture {
	t.Helper()
	ctx := t.Context()
	f := &environmentFixture{namespace: fmt.Sprintf("test-environments-%d", namespaces.Add(1))}
	var err error
	if f.objects, err = client.NewWithWatch(api.Config, client.Options{Scheme: testscheme.New(t)}); err != nil {
		t.Fatal(err)
	}
	if _, err := api.ServiceAccount(ctx, auth.Account{Namespace: f.namespace, Name: "default"}); err != nil {
		t.Fatal(err)
	}
	f.rows, f.db = recordstoretesting.Listening(t)
	f.environment = &environmentapi.Environment{
		Name: testEnvironment, Namespace: f.namespace,
		Spec: environmentapi.EnvironmentSpec{Template: "test-template"},
	}
	if err := f.rows.Create(ctx, f.environment); err != nil {
		t.Fatal(err)
	}
	f.createReadyPod(t, testPod)
	f.environment.Status = environmentapi.EnvironmentStatus{
		OperatingMode: environmentapi.OperatingModeRunning,
		Incarnation:   &environmentapi.Incarnation{Name: f.pod.Name, UID: string(f.pod.UID)},
		Conditions: []metav1.Condition{{
			Type: environmentapi.ConditionRunning, Status: metav1.ConditionTrue, Reason: "Ready", LastTransitionTime: metav1.Now(),
		}},
	}
	if err := f.rows.WriteStatus(ctx, f.environment); err != nil {
		t.Fatal(err)
	}
	if f.runtimeToken, err = api.PodToken(ctx, f.pod, testAudience); err != nil {
		t.Fatal(err)
	}
	if f.dispatcherToken, err = api.WorkloadToken(ctx, dispatcherAccount, testAudience); err != nil {
		t.Fatal(err)
	}
	if f.unboundDispatcherToken, err = api.UnboundToken(ctx, dispatcherAccount, testAudience); err != nil {
		t.Fatal(err)
	}
	if f.appToken, err = api.WorkloadToken(ctx, appAccount, testAudience); err != nil {
		t.Fatal(err)
	}
	if f.executorToken, err = api.WorkloadToken(ctx, executorAccount, testAudience); err != nil {
		t.Fatal(err)
	}
	if f.controllerToken, err = api.WorkloadToken(ctx, controllerAccount, testAudience); err != nil {
		t.Fatal(err)
	}
	f.ca = tlstest.NewCA(t)
	f.serverTLS = f.ca.Issue(t, peertls.RuntimeProxyURI)
	uri, err := workloadid.ID{Namespace: f.namespace, Name: f.environment.Name, CredentialID: f.pod.Labels[environmentapi.EnvironmentRuntimeCredentialMetadataKey]}.URI()
	if err != nil {
		t.Fatal(err)
	}
	f.runtimeTLS = f.ca.Issue(t, uri)
	return f
}

func (f *environmentFixture) createReadyPod(t *testing.T, name string) {
	t.Helper()
	ctx := t.Context()
	var err error
	automount := false
	pods := api.Clientset.CoreV1().Pods(f.namespace)
	f.pod, err = pods.Create(ctx, &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name: name, Namespace: f.namespace,
			Labels: map[string]string{
				environmentapi.EnvironmentRuntimeCredentialMetadataKey: "test-environment-runtime-credential",
				reference.EnvironmentLabel:                             testEnvironment, reference.EnvironmentUIDLabel: string(f.environment.UID),
			},
		},
		Spec: corev1.PodSpec{
			ServiceAccountName:           "default",
			AutomountServiceAccountToken: &automount,
			Containers:                   []corev1.Container{{Name: "runner", Image: "registry.test/unused"}},
		},
	}, metav1.CreateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	f.pod.Status = corev1.PodStatus{Phase: corev1.PodRunning, PodIP: "192.0.2.20", Conditions: []corev1.PodCondition{{
		Type: corev1.PodReady, Status: corev1.ConditionTrue,
	}}}
	if f.pod, err = pods.UpdateStatus(ctx, f.pod, metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
}

// newServer is a Server replica serving the fixture's namespace. It reads the Environment's row and the API server
// directly.
func (f *environmentFixture) newServer(t *testing.T) *Server {
	t.Helper()
	health := watchhealth.New()
	health.MarkSynced()
	return f.newServerReading(t, f.objects, health)
}

func (f *environmentFixture) newServerReading(t *testing.T, objects client.Reader, health *watchhealth.Health) *Server {
	t.Helper()
	server, err := New(Config{
		Namespace:          f.namespace,
		RunnerSecurity:     peertls.Security{Mode: peertls.MutualTLS, TLS: &f.serverTLS},
		RuntimeReaders:     []string{peertls.AppURI},
		ControllerServices: []string{peertls.SandboxControllerURI},
		ControlTiming:      ControlTiming{LivenessTimeout: 10 * time.Second},
	}, objects, f.rows, health, f.identities(t))
	if err != nil {
		t.Fatal(err)
	}
	return server
}

// identities reads the fixture's Identities through PolicyService.
func (f *environmentFixture) identities(t *testing.T) auth.IdentityUIDReader {
	t.Helper()
	return policyservicetesting.New(t, f.namespace, peertls.RuntimeProxyURI).View()
}

func (f *environmentFixture) callerContext(service string) context.Context {
	return metadata.NewOutgoingContext(grpcmethods.Caller(context.Background(), service),
		metadata.Pairs(environmentruntimeclient.EnvironmentUIDMetadataKey, string(f.environment.UID)))
}

var proxyCallers = []string{
	peertls.AppURI, peertls.GitHubObserverURI, peertls.SessionsURI,
	peertls.SandboxControllerURI, peertls.CentralSamplerURI, peertls.SessionDispatcherURI,
}

func serveServer(t *testing.T, g *Server, register func(*grpc.Server)) *grpcmethods.TLSServer {
	t.Helper()
	return grpcmethods.ServeTLSWithTimeout(t, 0, peertls.RuntimeProxyURI, serverMethods(t, g), register, proxyCallers...)
}

func runObserver(t *testing.T, g *Server, destination runtimeDestination) (context.CancelFunc, <-chan struct{}, <-chan error) {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	result := make(chan error, 1)
	go func() {
		result <- g.observeRuntime(ctx, destination)
		close(done)
	}()
	t.Cleanup(func() {
		cancel()
		waitObserver(t, done)
	})
	return cancel, done, result
}

func waitObserver(t *testing.T, done <-chan struct{}) {
	t.Helper()
	channeltest.ClosedWithin(t, 5*time.Second, done, "Runtime observer shutdown")
}

func awaitConnection(t *testing.T, g *Server, environmentUID, bootID string, done <-chan struct{}) *runtimeConnection {
	t.Helper()
	deadline := time.NewTimer(5 * time.Second)
	defer deadline.Stop()
	poll := time.NewTicker(time.Millisecond)
	defer poll.Stop()
	for {
		if connection, err := g.connections.holder(environmentUID); err == nil && connection.bootID == bootID {
			return connection
		}
		select {
		case <-done:
			t.Fatalf("Runtime observer stopped before becoming callable at boot %q", bootID)
		case <-deadline.C:
			t.Fatalf("Runtime observer did not become callable at boot %q", bootID)
		case <-poll.C:
		}
	}
}

func assignedGateway(t *testing.T, c *runtimeConnection) *Gateway {
	t.Helper()
	d := c.destination
	if d.peerURI == "" {
		uri, err := (workloadid.ID{Namespace: d.identity.Namespace, Name: d.identity.Name, CredentialID: "test-peer"}).URI()
		if err != nil {
			t.Fatal(err)
		}
		d.peerURI = uri
		c.destination = d
	}
	host, portString, err := net.SplitHostPort(d.target)
	if err != nil {
		t.Fatal(err)
	}
	port, err := strconv.Atoi(portString)
	if err != nil {
		t.Fatal(err)
	}
	uid := d.identity.Uid
	a := &environmentpb.RuntimeAssignment{EnvironmentUid: uid, EnvironmentName: d.identity.Name, IncarnationUid: d.podUID, ExpectedPeerUri: d.peerURI, Host: host, Port: uint32(port), AcceptedBootId: c.bootID, Generation: 1, Admission: environmentpb.RuntimeAdmission_RUNTIME_ADMISSION_SERVING}
	o := &AssignmentObserver{config: AssignmentObserverConfig{LivenessTimeout: 10 * time.Second}, expires: time.Now().Add(time.Minute), assignments: map[string]*environmentpb.RuntimeAssignment{uid: a}, live: map[string]*runtimeConnection{uid: c}}
	return NewGatewayProxy(o)
}
