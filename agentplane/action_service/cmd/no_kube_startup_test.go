package main

import (
	"context"
	"crypto/x509"
	"errors"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/action_service/api/contracts/action_servicepb"
	"github.com/agentydragon/ducktape/agentplane/action_service/migrations"
	"github.com/agentydragon/ducktape/agentplane/identity/auth/listener"
	workloadapi "github.com/agentydragon/ducktape/agentplane/identity/credentials/api/v1alpha1"
	"github.com/agentydragon/ducktape/agentplane/identity/credentials/workloadid"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	peertesting "github.com/agentydragon/ducktape/agentplane/net/peertls/testing"
	policyapi "github.com/agentydragon/ducktape/agentplane/policy/api/v1alpha1"
	"github.com/agentydragon/ducktape/agentplane/policy_controller/testing/policyservice"
	"github.com/agentydragon/ducktape/agentplane/testing/postgres"
	"github.com/google/uuid"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	healthpb "google.golang.org/grpc/health/grpc_health_v1"
	"google.golang.org/grpc/status"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
)

const (
	noKubePolicyNamespace   = "no-kube-actions-policy"
	noKubeWorkloadNamespace = "no-kube-actions-workloads"
	noKubeCallDeadline      = 30 * time.Second
)

var noKubeActionsDatabase *postgres.Database

func TestMain(m *testing.M) {
	os.Exit(postgres.RunIntegrationTests(m.Run, migrations.Up, &noKubeActionsDatabase))
}

func TestRunServesPolicyServiceWorkloadSVIDWithoutKubernetes(t *testing.T) {
	setKubernetesUnavailable(t)

	ca := peertesting.NewCA(t)
	policy := policyservice.NewAPIOnlyWithWorkloadReader(
		t, noKubeActionsDatabase.Clone(t), noKubePolicyNamespace,
		[]string{peertls.ActionsURI}, nil, ca, peertls.ActionsURI, []string{noKubeWorkloadNamespace},
	)
	identity := policy.CreateIdentityAndWait(t, "no-kube-actions-"+uuid.NewString())
	policy.SeedDatabasePolicySet(t, "no-kube-read-policy", policyapi.PolicySetSpec{Rules: []policyapi.Rule{{
		Type: "action_auto_approve",
		Policy: &policyapi.ActionPolicy{
			Type: "exact_actions", Actions: map[string]policyapi.ActionNames{"unused": {"read"}},
		},
	}}})
	policy.GrantIdentityPolicy(t, identity, "no-kube-read-policy")

	credentialID := "0123456789abcdef0123456789abcdef"
	workload := workloadid.ID{Namespace: noKubeWorkloadNamespace, Name: "actions-caller", CredentialID: credentialID}
	workloadURI, err := workload.URI()
	if err != nil {
		t.Fatal(err)
	}
	policy.ImportWorkloads(t, &workloadapi.WorkloadCredential{
		ObjectMeta: metav1.ObjectMeta{
			Namespace: workload.Namespace, Name: workload.Name, UID: types.UID(uuid.NewString()), Generation: 1,
		},
		Spec: workloadapi.WorkloadCredentialSpec{Subject: workloadapi.Subject{Identity: &workloadapi.IdentitySubject{
			Name: identity.Name, UID: types.UID(identity.UID),
		}}},
		Status: workloadapi.WorkloadCredentialStatus{CredentialID: credentialID, URI: workloadURI, ObservedGeneration: 1},
	})

	serving := ca.IssueWithUsage(t, peertls.ActionsURI, x509.ExtKeyUsageServerAuth)
	c := defaultConfig()
	c.DatabaseURL = noKubeActionsDatabase.Clone(t)
	c.PolicyNamespace = noKubePolicyNamespace
	c.PolicyService = policy.PeerFor(peertls.ActionsURI)
	c.ResolveWorkloadsViaPolicyService = true
	c.CallerServiceAccountNamespaces = []string{noKubeWorkloadNamespace}
	c.RPC = listener.Config{
		ListenAddress: freeTCPAddress(t),
		TLS:           &listener.TLS{CertFile: serving.CertFile, KeyFile: serving.KeyFile},
		Auth:          []*listener.SPIFFEAuth{{CAFile: ca.RootFile}},
	}

	ctx, cancel := context.WithCancel(t.Context())
	served := make(chan error, 1)
	go func() { served <- run(ctx, c) }()
	var runErr error
	joined := false
	stop := func() error {
		cancel()
		if !joined {
			select {
			case runErr = <-served:
				joined = true
			case <-time.After(noKubeCallDeadline):
				runErr = errors.New("Actions did not stop after cancellation")
				joined = true
			}
		}
		return runErr
	}
	t.Cleanup(func() {
		if err := stop(); !errors.Is(err, context.Canceled) {
			t.Errorf("Actions stopped with %v during cleanup, want context cancellation", err)
		}
	})

	caller := ca.Issue(t, workloadURI)
	callerCredentials, err := caller.ClientCredentials(peertls.ActionsURI)
	if err != nil {
		t.Fatal(err)
	}
	connection, err := grpc.NewClient(c.RPC.ListenAddress, grpc.WithTransportCredentials(callerCredentials))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = connection.Close() })

	deadline := time.Now().Add(noKubeCallDeadline)
	for {
		select {
		case runErr = <-served:
			joined = true
			t.Fatalf("Actions exited before becoming ready: %v", runErr)
		default:
		}
		probeCtx, stopProbe := context.WithTimeout(t.Context(), time.Second)
		response, probeErr := healthpb.NewHealthClient(connection).Check(probeCtx, &healthpb.HealthCheckRequest{})
		stopProbe()
		if probeErr == nil && response.GetStatus() == healthpb.HealthCheckResponse_SERVING {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("Actions did not become ready without Kubernetes: %v", probeErr)
		}
		time.Sleep(20 * time.Millisecond)
	}

	callCtx, stopCall := context.WithTimeout(t.Context(), noKubeCallDeadline)
	defer stopCall()
	policyResponse, err := action_servicepb.NewActionServiceClient(connection).GetActionPolicy(
		callCtx, &action_servicepb.GetActionPolicyRequest{},
	)
	if err != nil {
		t.Fatalf("workload-authenticated ActionService.GetActionPolicy: %v", err)
	}
	if got := policyResponse.GetActionPolicy().GetIdentity(); got.GetName() != identity.Name || got.GetUid() != identity.UID {
		t.Fatalf("the authenticated workload acted as Identity %+v, want %s/%s", got, identity.Name, identity.UID)
	}

	foreignWorkload := workloadid.ID{Namespace: "unserved-namespace", Name: "actions-caller", CredentialID: credentialID}
	foreignURI, err := foreignWorkload.URI()
	if err != nil {
		t.Fatal(err)
	}
	foreign := ca.Issue(t, foreignURI)
	foreignCredentials, err := foreign.ClientCredentials(peertls.ActionsURI)
	if err != nil {
		t.Fatal(err)
	}
	foreignConnection, err := grpc.NewClient(c.RPC.ListenAddress, grpc.WithTransportCredentials(foreignCredentials))
	if err != nil {
		t.Fatal(err)
	}
	defer foreignConnection.Close()
	if _, err := action_servicepb.NewActionServiceClient(foreignConnection).GetActionPolicy(
		callCtx, &action_servicepb.GetActionPolicyRequest{},
	); status.Code(err) != codes.Unauthenticated {
		t.Fatalf("out-of-scope workload call = %v, want UNAUTHENTICATED", err)
	}

	if err := stop(); !errors.Is(err, context.Canceled) {
		t.Fatalf("Actions stopped with %v, want context cancellation", err)
	}
}

func TestRunDirectWorkloadReaderStillRequiresKubernetes(t *testing.T) {
	setKubernetesUnavailable(t)
	c := defaultConfig()
	c.DatabaseURL = noKubeActionsDatabase.Clone(t)
	c.CallerServiceAccountNamespaces = []string{noKubeWorkloadNamespace}
	c.RPC.Auth = []*listener.SPIFFEAuth{{CAFile: filepath.Join(t.TempDir(), "unused-ca.pem")}}

	_, want := inClusterDeps(c)
	if want == nil {
		t.Fatal("inClusterDeps succeeded without Kubernetes configuration")
	}
	if got := run(t.Context(), c); got == nil || got.Error() != want.Error() {
		t.Fatalf("direct-reader startup error = %v, want Kubernetes configuration error %v", got, want)
	}
}

func setKubernetesUnavailable(t *testing.T) {
	t.Helper()
	t.Setenv("KUBERNETES_SERVICE_HOST", "")
	t.Setenv("KUBERNETES_SERVICE_PORT", "")
	t.Setenv("KUBECONFIG", filepath.Join(t.TempDir(), "missing-kubeconfig"))
}

func freeTCPAddress(t *testing.T) string {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	address := listener.Addr().String()
	if err := listener.Close(); err != nil {
		t.Fatal(err)
	}
	return address
}
