package controlplane

import (
	"context"
	"errors"
	"os"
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

func TestConfiguredHarnessNamesRoundTripThroughEnvironmentService(t *testing.T) {
	t.Setenv(configFileEnv, settingsFile(t, validSettings+catalogSettings))
	c, err := LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	config := c.settings.GetEnvironmentService()
	catalog, err := runtimeconfig.CatalogFromConfig(config.GetRuntimeCatalog())
	if err != nil {
		t.Fatal(err)
	}
	if got := catalog.Models.Harnesses; len(got) != 1 || len(got["HARNESS_CLAUDE"]) != 1 || got["HARNESS_CLAUDE"][0] != "model-a" {
		t.Fatalf("LoadConfig returned noncanonical harness catalog: %#v", got)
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

func TestScopedWriterHandoff(t *testing.T) {
	_, db := recordstoretesting.Listening(t)
	c := clientfake.NewClientBuilder().Build()
	current := "old"
	gate := func(id string) *writerGate {
		return &writerGate{reader: c, writer: c, namespace: "test", locks: db, leader: func(ctx context.Context) error {
			if current != id {
				return errors.New("lost election")
			}
			return ctx.Err()
		}}
	}
	old, next := gate("old"), gate("next")
	forbidden := func(context.Context) error { t.Fatal("overlapping or stale writer"); return nil }
	pass := func(ctx context.Context) error { return ctx.Err() }
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	if err := old.run(ctx, "one", func(drain context.Context) error {
		current = "next"
		cancel()
		if next.run(t.Context(), "one", forbidden) == nil {
			t.Fatal("successor admitted before drain")
		}
		if err := next.run(t.Context(), "two", pass); err != nil {
			t.Fatalf("unrelated key blocked: %v", err)
		}
		return drain.Err()
	}); err != nil {
		t.Fatal(err)
	}
	if old.run(t.Context(), "one", forbidden) == nil {
		t.Fatal("stale writer admitted")
	}
	if err := next.run(t.Context(), "one", func(context.Context) error { return context.DeadlineExceeded }); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal(err)
	}
	if err := next.run(t.Context(), "one", pass); err != nil {
		t.Fatal(err)
	}
	// Kill only our lock connection in this test's isolated PostgreSQL
	// database. The server must release the transaction even when the
	// controller cannot send COMMIT or ROLLBACK.
	err := next.run(t.Context(), "one", func(ctx context.Context) error {
		var killed bool
		if err := db.QueryRowContext(ctx, `SELECT pg_terminate_backend(pid, 5000)
		FROM pg_locks WHERE locktype='advisory' AND granted AND objsubid=1
		AND database=(SELECT oid FROM pg_database WHERE datname=current_database())
		AND (classid::bigint<<32 | objid::bigint)=hashtextextended('agentplane/sandbox/test/one',0)`).Scan(&killed); err != nil || !killed {
			t.Fatalf("terminating lock connection: %v", err)
		}
		return nil
	})
	if err == nil {
		t.Fatal("transaction survived connection loss")
	}
	if err := next.run(t.Context(), "one", pass); err != nil {
		t.Fatalf("lost connection stranded Sandbox: %v", err)
	}
}
