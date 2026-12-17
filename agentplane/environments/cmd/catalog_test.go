package main

import (
	"os"
	"strings"
	"testing"

	"github.com/agentydragon/ducktape/agentplane/environments/internal/sandboxclaims"
	"github.com/agentydragon/ducktape/agentplane/environments/testing/testscheme"

	"github.com/agentydragon/ducktape/agentplane/environments/internal/recordstore"
	recordstoretesting "github.com/agentydragon/ducktape/agentplane/environments/internal/recordstore/testing"
	"github.com/agentydragon/ducktape/agentplane/environments/internal/resume"
	environmentservice "github.com/agentydragon/ducktape/agentplane/environments/internal/service"
	"github.com/agentydragon/ducktape/agentplane/environments/lifecycle"
	environmentpb "github.com/agentydragon/ducktape/agentplane/environments/v1"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	policyservicetesting "github.com/agentydragon/ducktape/agentplane/policy_controller/testing/policyservice"
	sessionpb "github.com/agentydragon/ducktape/agentplane/proto/session"
	"github.com/agentydragon/ducktape/agentplane/sandboxes/api"
	"github.com/agentydragon/ducktape/agentplane/sandboxes/runtimeconfig"
	"github.com/agentydragon/ducktape/agentplane/testing/grpcmethods"
	"google.golang.org/grpc"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/sets"
	clientfake "sigs.k8s.io/controller-runtime/pkg/client/fake"
)

func TestMain(m *testing.M) {
	os.Exit(recordstoretesting.RunTests(func() int { return policyservicetesting.RunTests(m.Run) }))
}

const catalogSettings = `environment_service:
  policy_namespace: agentplane
  rpc:
    listen_address: ":8082"
    tls: {cert_file: /tmp/server-cert, key_file: /tmp/server-key}
    auth: [{mode: spiffe, ca_file: /tmp/ca}]
  service_readers: [spiffe://agentplane/app]
  runtime_catalog:
    models:
      models:
        - model: model-a
          display_name: Model A
          reasoning_efforts: [high]
      harnesses:
        HARNESS_CLAUDE: [model-a]
    templates:
      runner-vm:
        workspace_root: /state/workspaces
        workspace_provenance: DEPLOYMENT_CONFIG
        workspace_root_enforced: false
        creates_missing_cwd: true
`

// Harness lists are ListValues, which protovalidate-py cannot inspect, so Go checks them.
func TestRuntimeCatalogHarnessesListConfiguredModels(t *testing.T) {
	for name, harness := range map[string]string{
		"unknown model": "HARNESS_CLAUDE: [model-a, model-b]",
		"non-string":    "HARNESS_CLAUDE: [model-a, 7]",
	} {
		t.Run(name, func(t *testing.T) {
			t.Setenv(configFileEnv, settingsFile(t, validSettings+strings.Replace(catalogSettings, "HARNESS_CLAUDE: [model-a]", harness, 1)))
			if _, err := loadConfig(); err == nil {
				t.Fatal("accepted a harness listing no configured model")
			}
		})
	}
}

func TestConfiguredHarnessNamesRoundTripThroughEnvironmentService(t *testing.T) {
	t.Setenv(configFileEnv, settingsFile(t, validSettings+catalogSettings))
	c, err := loadConfig()
	if err != nil {
		t.Fatal(err)
	}
	config := c.settings.GetEnvironmentService()
	catalog, err := runtimeconfig.CatalogFromConfig(config.GetRuntimeCatalog())
	if err != nil {
		t.Fatal(err)
	}
	if got := catalog.Models.Harnesses; len(got) != 1 || len(got["HARNESS_CLAUDE"]) != 1 || got["HARNESS_CLAUDE"][0] != "model-a" {
		t.Fatalf("loadConfig returned noncanonical harness catalog: %#v", got)
	}

	sandboxUID := types.UID("00000000-0000-4000-8000-00000000000c")
	controller := true
	sandbox := &api.Sandbox{
		ObjectMeta: metav1.ObjectMeta{Namespace: "agentplane", Name: "workspace", UID: sandboxUID},
		Spec:       api.SandboxSpec{Template: "runner-vm"},
	}
	executionAccount := &corev1.ServiceAccount{ObjectMeta: metav1.ObjectMeta{
		Namespace: "agentplane", Name: "workspace", UID: "execution-account-uid",
		OwnerReferences: []metav1.OwnerReference{{
			APIVersion: api.GroupVersion.String(), Kind: "Sandbox", Name: "workspace", UID: sandboxUID, Controller: &controller,
		}},
	}}
	rows, db := recordstoretesting.Listening(t)
	recordstoretesting.Record(t, db, sandbox)
	objects := clientfake.NewClientBuilder().WithScheme(testscheme.New(t)).WithObjects(executionAccount).Build()
	identities := policyservicetesting.New(t, "agentplane", peertls.SandboxControllerURI).View()
	lifecycleManager, err := resume.NewManager(lifecycle.Options{
		Namespace: "agentplane", Objects: objects, Records: recordstore.Records{Objects: objects, Store: rows},
		Identities: identities,
	})
	if err != nil {
		t.Fatal(err)
	}
	service, err := environmentservice.New(
		"agentplane", objects, identities, catalog, lifecycleManager,
		environmentservice.Options{
			Claims: sandboxclaims.Disabled(), ServiceReaders: sets.New(config.GetServiceReaders()...), Records: rows,
		},
	)
	if err != nil {
		t.Fatal(err)
	}
	methods, err := environmentservice.Callers{Readers: config.GetServiceReaders()}.Methods(nil)
	if err != nil {
		t.Fatal(err)
	}
	connection := grpcmethods.ServeTLS(t, peertls.SandboxControllerURI, methods, func(server *grpc.Server) {
		environmentpb.RegisterEnvironmentServiceServer(server, service)
	}, peertls.AppURI)
	client := environmentpb.NewEnvironmentServiceClient(connection)
	ctx := grpcmethods.Caller(t.Context(), peertls.AppURI)
	response, err := client.ListEnvironments(ctx, &environmentpb.ListEnvironmentsRequest{Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	if len(response.Items) != 1 || len(response.Items[0].GetConfiguration().GetConfigurations()) != 1 {
		t.Fatalf("discovery response = %+v", response)
	}
	harnessName := response.Items[0].GetConfiguration().GetConfigurations()[0].GetHarness()
	harnessValue, ok := sessionpb.Harness_value[harnessName]
	if !ok {
		t.Fatalf("discovery returned harness %q, which does not decode as SessionSpec.Harness", harnessName)
	}
	harness := sessionpb.Harness(harnessValue)
	if harness != sessionpb.Harness_HARNESS_CLAUDE {
		t.Fatalf("discovery harness decoded to %s", harness)
	}
}
