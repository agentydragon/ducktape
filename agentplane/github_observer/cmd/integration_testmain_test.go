package main

import (
	"context"
	"os"
	"testing"

	"github.com/agentydragon/ducktape/agentplane/github_observer/migrations"
	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	"github.com/agentydragon/ducktape/agentplane/policy/testing/policyservice"
	"github.com/agentydragon/ducktape/agentplane/testing/kubeapiserver"
	"github.com/agentydragon/ducktape/agentplane/testing/postgres"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

var (
	integrationDatabase *postgres.Database
	kube                *kubeapiserver.Server
	// environmentToken proves the ServiceAccount of the Sandbox sandboxName, which a Sandbox runs as by its own
	// name.
	environmentToken string
	// environmentUID is the UID of the acceptance workloads' Sandbox sandboxName.
	environmentUID string
)

func TestMain(m *testing.M) {
	os.Exit(policyservice.RunTests(func() int {
		return postgres.RunIntegrationTests(func() int {
			return kubeapiserver.Run(m, useAPIServer)
		}, migrations.Up, &integrationDatabase)
	}))
}

func useAPIServer(server *kubeapiserver.Server) (err error) {
	kube = server
	ctx := context.Background()
	if _, err := server.Clientset.CoreV1().Namespaces().Create(ctx, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: testNamespace}}, metav1.CreateOptions{}); err != nil {
		return err
	}
	environmentToken, err = server.WorkloadToken(ctx, auth.Account{Namespace: testNamespace, Name: sandboxName}, testAudience)
	return err
}
