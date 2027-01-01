package controlplane

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/environmentclaims"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/testing/testscheme"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/api/environmentpb"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/environmentapi"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/recordstore"
	recordstoretesting "github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/recordstore/testing"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/resume"
	environmentservice "github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/service"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/lifecycle"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/runtimeconfig"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	policyservicetesting "github.com/agentydragon/ducktape/agentplane/policy/testing/policyservice"
	sessionpb "github.com/agentydragon/ducktape/agentplane/proto/session"
	"github.com/agentydragon/ducktape/agentplane/testing/grpcmethods"
	"google.golang.org/grpc"
	"k8s.io/apimachinery/pkg/types"
	clientfake "sigs.k8s.io/controller-runtime/pkg/client/fake"
)

func TestMain(m *testing.M) {
	os.Exit(recordstoretesting.RunTests(func() int { return policyservicetesting.RunTests(m.Run) }))
}

func TestConfiguredHarnessNamesRoundTripThroughEnvironmentService(t *testing.T) {
	t.Setenv(configFileEnv, settingsFile(t, validSettings))
	c, err := LoadControlPlaneConfig(testDatabaseURL)
	if err != nil {
		t.Fatal(err)
	}
	config := c.settings.GetEnvironmentService()
	catalog, err := runtimeconfig.CatalogFromConfig(config.GetRuntimeCatalog())
	if err != nil {
		t.Fatal(err)
	}
	if got := catalog.Models.Harnesses; len(got) != 1 || len(got["HARNESS_CLAUDE"]) != 1 || got["HARNESS_CLAUDE"][0] != "model-a" {
		t.Fatalf("LoadControlPlaneConfig returned noncanonical harness catalog: %#v", got)
	}

	environmentUID := types.UID("00000000-0000-4000-8000-00000000000c")
	environment := &environmentapi.Environment{
		Namespace: "agentplane", Name: "workspace", UID: environmentUID,
	}
	rows, db := recordstoretesting.Listening(t)
	recordstoretesting.Record(t, db, environment)
	objects := clientfake.NewClientBuilder().WithScheme(testscheme.New(t)).Build()
	identities := policyservicetesting.New(t, "agentplane", peertls.EnvironmentControllerURI).View()
	lifecycleManager, err := resume.NewManager(lifecycle.Options{
		Namespace: "agentplane", Objects: objects, Records: recordstore.Records{Store: rows},
		Identities: identities,
	})
	if err != nil {
		t.Fatal(err)
	}
	service, err := environmentservice.New(
		"agentplane", objects, identities, catalog, lifecycleManager,
		environmentservice.Options{
			Claims: environmentclaims.Disabled(), Records: rows, MinimumIdleSuspendAfter: time.Minute,
		},
	)
	if err != nil {
		t.Fatal(err)
	}
	methods, err := environmentservice.DirectServiceMethods{peertls.AppURI: config.GetServiceCallerMethods().GetCallers()[peertls.AppURI].GetMethods()}.Methods(nil)
	if err != nil {
		t.Fatal(err)
	}
	connection := grpcmethods.ServeTLS(t, peertls.EnvironmentControllerURI, methods, func(server *grpc.Server) {
		environmentpb.RegisterEnvironmentServiceServer(server, service)
	}, peertls.AppURI)
	client := environmentpb.NewEnvironmentServiceClient(connection)
	ctx := grpcmethods.Caller(t.Context(), peertls.AppURI)
	basic, err := client.ListEnvironments(ctx, &environmentpb.ListEnvironmentsRequest{
		Limit: 10, View: environmentpb.EnvironmentView_ENVIRONMENT_VIEW_BASIC,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(basic.GetItems()) != 1 || basic.GetItems()[0].GetUid() != string(environmentUID) {
		t.Fatalf("basic discovery response = %v", basic)
	}
	if config := basic.GetItems()[0].GetConfiguration(); len(config.GetConfigurations()) != 0 ||
		config.GetConfigurationsAvailability() != environmentpb.Availability_AVAILABILITY_UNSPECIFIED ||
		config.GetWorkspace() == nil {
		t.Fatalf("basic discovery did not keep workspace guidance alone: %v", config)
	}
	response, err := client.ListEnvironments(ctx, &environmentpb.ListEnvironmentsRequest{
		Limit: 10, View: environmentpb.EnvironmentView_ENVIRONMENT_VIEW_FULL,
	})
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
	old := &writerGate{namespace: "test", locks: db, timeout: time.Minute}
	next := &writerGate{namespace: "test", locks: db, timeout: time.Minute}
	forbidden := func(context.Context) error { t.Fatal("overlapping or stale writer"); return nil }
	pass := func(ctx context.Context) error { return ctx.Err() }
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	if err := old.run(ctx, "one", func(drain context.Context) error {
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
	if old.run(ctx, "one", forbidden) == nil {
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
		terminateWriter(t, db, recordstore.WriterKey(next.namespace, "one"))
		return nil
	})
	if err == nil {
		t.Fatal("transaction survived connection loss")
	}
	if err := next.run(t.Context(), "one", pass); err != nil {
		t.Fatalf("lost connection stranded Environment: %v", err)
	}
}

func terminateWriter(t *testing.T, db *sql.DB, key string) {
	t.Helper()
	var killed bool
	if err := db.QueryRowContext(t.Context(), `SELECT pg_terminate_backend(pid, 5000)
		FROM pg_locks WHERE locktype='advisory' AND granted AND objsubid=1
		AND database=(SELECT oid FROM pg_database WHERE datname=current_database())
		AND (classid::bigint<<32 | objid::bigint)=hashtextextended($1,0)`, key).Scan(&killed); err != nil || !killed {
		t.Fatalf("terminating lock connection for %q: %v", key, err)
	}
}
