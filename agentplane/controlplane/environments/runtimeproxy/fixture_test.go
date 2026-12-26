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
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/environmentruntimeclient"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/recordstore"
	recordstoretesting "github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/recordstore/testing"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/sandboxapi"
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
	testAudience = "test-gateway"
	testSandbox  = "test-sandbox-a"
	testPod      = "test-runner-pod-a"
)

var (
	// api is the API server the binary's tests share; each test's Sandbox is in a namespace of its own.
	api        *kubeapiserver.Server
	namespaces atomic.Int32

	dispatcherAccount = auth.Account{Namespace: "test-dispatchers", Name: "test-dispatcher"}
	appAccount        = auth.Account{Namespace: "test-apps", Name: "test-app"}
	executorAccount   = auth.Account{Namespace: "test-samplers", Name: "test-sampler"}
	controllerAccount = auth.Account{Namespace: "test-system", Name: "test-sandbox-controller"}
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

// sandboxFixture is a Running Sandbox whose runtime Pod is Ready, in a namespace of the test's own, with
// valid legacy tokens used to verify that bearer callers are rejected. The Sandbox is a row of rows, which db holds.
type sandboxFixture struct {
	namespace                                              string
	sandbox                                                *sandboxapi.Sandbox
	pod                                                    *corev1.Pod
	objects                                                client.WithWatch
	rows                                                   *recordstore.Store
	db                                                     *sql.DB
	runtimeToken, appToken, executorToken, controllerToken string
	dispatcherToken, unboundDispatcherToken                string
	ca                                                     *tlstest.CA
	serverTLS, runtimeTLS                                  peertls.Config
}

func newSandboxFixture(t *testing.T) *sandboxFixture {
	t.Helper()
	ctx := t.Context()
	f := &sandboxFixture{namespace: fmt.Sprintf("test-sandboxes-%d", namespaces.Add(1))}
	var err error
	if f.objects, err = client.NewWithWatch(api.Config, client.Options{Scheme: testscheme.New(t)}); err != nil {
		t.Fatal(err)
	}
	if _, err := api.ServiceAccount(ctx, auth.Account{Namespace: f.namespace, Name: "default"}); err != nil {
		t.Fatal(err)
	}
	f.rows, f.db = recordstoretesting.Listening(t)
	f.sandbox = &sandboxapi.Sandbox{
		ObjectMeta: metav1.ObjectMeta{Name: testSandbox, Namespace: f.namespace},
		Spec:       sandboxapi.SandboxSpec{Template: "test-template"},
	}
	if err := f.rows.Create(ctx, f.sandbox); err != nil {
		t.Fatal(err)
	}
	automount := false
	pods := api.Clientset.CoreV1().Pods(f.namespace)
	f.pod, err = pods.Create(ctx, &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name: testPod, Namespace: f.namespace,
			Labels: map[string]string{
				sandboxapi.EnvironmentRuntimeCredentialMetadataKey: "test-environment-runtime-credential",
				reference.SandboxLabel:                             testSandbox, reference.SandboxUIDLabel: string(f.sandbox.UID),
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
	f.sandbox.Status = sandboxapi.SandboxStatus{
		OperatingMode: sandboxapi.OperatingModeRunning,
		Incarnation:   &sandboxapi.Incarnation{Name: f.pod.Name, UID: string(f.pod.UID)},
		Conditions: []metav1.Condition{{
			Type: sandboxapi.ConditionRunning, Status: metav1.ConditionTrue, Reason: "Ready", LastTransitionTime: metav1.Now(),
		}},
	}
	if err := f.rows.WriteStatus(ctx, f.sandbox); err != nil {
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
	uri, err := workloadid.ID{Namespace: f.namespace, Name: f.sandbox.Name, CredentialID: f.pod.Labels[sandboxapi.EnvironmentRuntimeCredentialMetadataKey]}.URI()
	if err != nil {
		t.Fatal(err)
	}
	f.runtimeTLS = f.ca.Issue(t, uri)
	return f
}

// newServer is a Server replica serving the fixture's namespace. It reads the Sandbox's row and the API server
// directly.
func (f *sandboxFixture) newServer(t *testing.T) *Server {
	t.Helper()
	health := watchhealth.New()
	health.MarkSynced()
	return f.newServerReading(t, f.reader(f.objects), health)
}

// reader reads the Sandbox's row, and every other kind from objects.
func (f *sandboxFixture) reader(objects client.Reader) client.Reader {
	return recordstore.Reader{Store: f.rows, Objects: objects}
}

func (f *sandboxFixture) newServerReading(t *testing.T, objects client.Reader, health *watchhealth.Health) *Server {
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
func (f *sandboxFixture) identities(t *testing.T) auth.IdentityUIDReader {
	t.Helper()
	return policyservicetesting.New(t, f.namespace, peertls.RuntimeProxyURI).View()
}

func (f *sandboxFixture) callerContext(service string) context.Context {
	return metadata.NewOutgoingContext(grpcmethods.Caller(context.Background(), service),
		metadata.Pairs(environmentruntimeclient.EnvironmentUIDMetadataKey, string(f.sandbox.UID)))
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

func awaitConnection(t *testing.T, g *Server, sandboxUID, bootID string, done <-chan struct{}) *runtimeConnection {
	t.Helper()
	deadline := time.NewTimer(5 * time.Second)
	defer deadline.Stop()
	poll := time.NewTicker(time.Millisecond)
	defer poll.Stop()
	for {
		if connection, err := g.connections.holder(sandboxUID); err == nil && connection.bootID == bootID {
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
		d.peerURI = "test-peer"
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
