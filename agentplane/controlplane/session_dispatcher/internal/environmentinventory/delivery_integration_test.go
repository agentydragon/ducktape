package environmentinventory

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/api/environmentpb"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/testing/servicetest"
	dispatcherpb "github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/api/session_dispatcherpb"
	"github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/dispatcher"
	"github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/internal/placement"
	"github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/internal/store"
	"github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/migrations"
	harnesshostpb "github.com/agentydragon/ducktape/agentplane/harness_host/harnesshostpb"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	transporttesting "github.com/agentydragon/ducktape/agentplane/net/peertls/testing"
	policyservicetesting "github.com/agentydragon/ducktape/agentplane/policy/testing/policyservice"
	"github.com/agentydragon/ducktape/agentplane/postgres/wakeups"
	commandpb "github.com/agentydragon/ducktape/agentplane/proto/command"
	environmentlifecyclepb "github.com/agentydragon/ducktape/agentplane/proto/environmentlifecyclepb"
	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"
	sessionpb "github.com/agentydragon/ducktape/agentplane/proto/session"
	"github.com/agentydragon/ducktape/agentplane/proto/sessionplacement"
	"github.com/agentydragon/ducktape/agentplane/testing/grpcserver"
	"github.com/agentydragon/ducktape/agentplane/testing/postgres"
	"github.com/google/uuid"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/wait"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

var deliveryDatabase *postgres.Database

func TestMain(m *testing.M) {
	os.Exit(servicetest.RunTests(func() int {
		return policyservicetesting.RunTests(func() int {
			return postgres.RunIntegrationTests(m.Run, migrations.Up, &deliveryDatabase)
		})
	}))
}

type observedCatalog struct {
	*Inventory
	scans atomic.Int32
}

func (c *observedCatalog) ListEnvironments(ctx context.Context) ([]dispatcher.EnvironmentSnapshot, error) {
	c.scans.Add(1)
	return c.Inventory.ListEnvironments(ctx)
}

type deliveryRuntime struct {
	harnesshostpb.UnimplementedHarnessHostServer
	opened   chan string
	commands chan string
}

func (r *deliveryRuntime) CreateSession(_ context.Context, request *harnesshostpb.CreateSessionRequest) (*harnesshostpb.CreateSessionResponse, error) {
	r.opened <- request.SessionId
	return &harnesshostpb.CreateSessionResponse{}, nil
}

func (r *deliveryRuntime) SubmitInput(_ context.Context, request *harnesshostpb.SubmitInputRequest) (*harnesshostpb.SubmitInputResponse, error) {
	r.commands <- request.CommandId
	return &harnesshostpb.SubmitInputResponse{}, nil
}

type noWake struct{}

func (noWake) RequestWake(context.Context, *environmentpb.WakeEnvironmentRequest, string) (*environmentlifecyclepb.WakeAssessment, error) {
	return nil, errors.New("test Sandbox should not need wake")
}

type deliveryFixture struct {
	plane       servicetest.ControlPlane
	ctx         context.Context
	queueStore  *store.Store
	dsn         string
	records     servicetest.Records
	environment *identitypb.EnvironmentTarget
	identity    *identitypb.Identity
	runtime     *deliveryRuntime
	sender      *dispatcher.HarnessHostClient
	catalog     *observedCatalog
}

func newDeliveryFixture(t *testing.T) *deliveryFixture {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	t.Cleanup(cancel)
	scheme := runtime.NewScheme()
	if err := corev1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	// The inventory reads Sandbox records and their Identities; no Pod or ServiceAccount exists here.
	objects := fake.NewClientBuilder().WithScheme(scheme).Build()
	namespace := "test-delivery-" + uuid.NewString()
	policy := policyservicetesting.New(t, namespace, peertls.SessionDispatcherURI)
	created := policy.CreateIdentityAndWait(t, "test-execution")
	identity := &identitypb.Identity{Name: created.Name, Uid: created.UID}
	environmentName := types.NamespacedName{Namespace: namespace, Name: "test-delivery"}
	records := servicetest.NewRecords(t)
	records.SeedTemplate(t, "test-template")
	environment := records.Seed(t, environmentName,
		servicetest.SeedSpec{Template: "test-template", Identity: identity, Running: true})
	records.SetReadiness(t, environmentName, metav1.Condition{Status: metav1.ConditionTrue, Reason: "TestReady"})
	plane := servicetest.NewControlPlane(t, namespace, objects, policy, records, nil)
	catalog, err := NewSource(plane.Sessions, namespace, policy.View())
	if err != nil {
		t.Fatal(err)
	}
	runCtx, stopRun := context.WithCancel(ctx)
	runDone := make(chan error, 1)
	go func() { runDone <- catalog.Run(runCtx) }()
	t.Cleanup(func() {
		stopRun()
		if err := <-runDone; !errors.Is(err, context.Canceled) {
			t.Error(err)
		}
	})
	if !catalog.WaitSynced(ctx) {
		t.Fatal("test inventory did not sync")
	}
	ca := transporttesting.NewCA(t)
	certificate := ca.Issue(t, peertls.RuntimeProxyURI)
	serverTLS, err := certificate.WorkloadServerTLSConfigWithServices(peertls.RuntimeProxyURI, true)
	if err != nil {
		t.Fatal(err)
	}
	server := grpc.NewServer(grpc.Creds(credentials.NewTLS(serverTLS)))
	receiver := &deliveryRuntime{opened: make(chan string, 256), commands: make(chan string, 256)}
	harnesshostpb.RegisterHarnessHostServer(server, receiver)
	target := grpcserver.Serve(t, server)
	dsn := deliveryDatabase.Clone(t)
	return &deliveryFixture{
		plane: plane,
		ctx:   ctx, queueStore: store.NewIsolatedStoreForTest(postgres.Open(t, dsn), 256), dsn: dsn, records: records, environment: environment,
		identity: identity, runtime: receiver,
		catalog: &observedCatalog{Inventory: catalog},
		sender: &dispatcher.HarnessHostClient{
			Namespace: namespace, Timeout: 5 * time.Second, TargetTemplate: target,
			GatewayTLS: ca.IssueClientTLS(t, peertls.SessionsURI, peertls.RuntimeProxyURI),
		},
	}
}

func (f *deliveryFixture) listen(t *testing.T, name string) *wakeups.Hub {
	t.Helper()
	target := postgres.URLWithApplicationName(t, f.dsn, name)
	hub, err := wakeups.Listen(f.ctx, target.String(), store.NotifyChannel)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = hub.Close() })
	return hub
}

func (f *deliveryFixture) start(t *testing.T, hub *wakeups.Hub) {
	t.Helper()
	ctx, cancel := context.WithCancel(f.ctx)
	worker := &dispatcher.DeliveryWorker{Store: f.queueStore, Catalog: f.catalog, Wake: noWake{}, Delivery: f.sender, Hub: hub, Ready: make(chan struct{})}
	done := make(chan struct{})
	var runErr error
	go func() { runErr = worker.Run(ctx); close(done) }()
	t.Cleanup(func() {
		cancel()
		<-done
		if !errors.Is(runErr, context.Canceled) {
			t.Errorf("worker stopped: %v", runErr)
		}
	})
	select {
	case <-worker.Ready:
	case <-done:
		t.Fatalf("worker stopped before Ready: %v", runErr)
	case <-f.ctx.Done():
		t.Fatal(f.ctx.Err())
	}
}

func (f *deliveryFixture) create(t *testing.T) string {
	t.Helper()
	id := uuid.NewString()
	spec := &sessionpb.SessionSpec{Placement: sessionplacement.ForHarness(sessionpb.Harness_HARNESS_CODEX, &sessionpb.ExactEnvironment{Name: f.environment.Name, Uid: f.environment.GetUid()})}
	_, err := f.queueStore.CreateSessionWithAdmissionCheck(f.ctx, id, f.environment.Name, f.environment.GetUid(), placement.PlacementOf(spec), spec, nil, store.SessionExecution{Identity: f.identity}, store.ServiceCaller{SPIFFEID: peertls.AppURI}, nil)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func (f *deliveryFixture) command(t *testing.T, session string) string {
	t.Helper()
	id := uuid.NewString()
	_, err := f.queueStore.Enqueue(f.ctx, session, f.environment.Name, f.environment.GetUid(), &commandpb.Command{CommandId: id, Operation: &commandpb.Command_SubmitInput{SubmitInput: &commandpb.SubmitInput{Text: "test input"}}}, store.ServiceCaller{SPIFFEID: peertls.AppURI})
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func (f *deliveryFixture) await(t *testing.T, channel <-chan string, expected string) {
	t.Helper()
	select {
	case id := <-channel:
		if id != expected {
			t.Fatalf("delivery = %q, want %q", id, expected)
		}
	case <-f.ctx.Done():
		t.Fatal(f.ctx.Err())
	}
}

func (f *deliveryFixture) until(t *testing.T, condition func(context.Context) (bool, error)) {
	t.Helper()
	if err := wait.PollUntilContextCancel(f.ctx, 10*time.Millisecond, true, condition); err != nil {
		t.Fatal(err)
	}
}

func (f *deliveryFixture) accepted(t *testing.T, id string) {
	t.Helper()
	f.until(t, func(ctx context.Context) (bool, error) {
		s, err := f.queueStore.GetSession(ctx, id)
		return err == nil && s.State == store.SessionAcceptedState, err
	})
}

func TestStartupRecoversMissedNotifyAndKeyedBurst(t *testing.T) {
	f := newDeliveryFixture(t)
	// No LISTEN connection exists when this commit's notification is sent.
	session := f.create(t)
	f.start(t, f.listen(t, "test-startup-listener"))
	f.await(t, f.runtime.opened, session)
	f.accepted(t, session)
	scans := f.catalog.scans.Load()
	// Keep the consumer busy while many distinct Session keys arrive; no bounded
	// notification channel may coalesce these into one lost routing key.
	var sessions []string
	for range 40 {
		sessions = append(sessions, f.create(t))
	}
	seen := map[string]bool{}
	for range sessions {
		select {
		case id := <-f.runtime.opened:
			seen[id] = true
		case <-f.ctx.Done():
			t.Fatal(f.ctx.Err())
		}
	}
	for _, id := range sessions {
		if !seen[id] {
			t.Fatalf("lost Session key %s", id)
		}
	}
	if got := f.catalog.scans.Load(); got != scans {
		t.Fatalf("ordinary NOTIFY caused inventory scans: %d -> %d", scans, got)
	}
}

func TestReconnectRecoversNotifyCommittedWhileListenerDisconnected(t *testing.T) {
	f := newDeliveryFixture(t)
	role := "test_listener_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	if _, err := f.queueStore.DB.ExecContext(f.ctx, `CREATE ROLE `+role+` LOGIN PASSWORD 'test-listener-password'`); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if _, err := f.queueStore.DB.Exec(`DROP ROLE ` + role); err != nil {
			t.Error(err)
		}
	})
	target := postgres.URLWithApplicationName(t, f.dsn, "test-gap-listener")
	target.User = url.UserPassword(role, "test-listener-password")
	gap, err := wakeups.Listen(f.ctx, target.String(), store.NotifyChannel)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = gap.Close() })
	f.start(t, gap)
	generation := gap.Generation()
	if _, err := f.queueStore.DB.ExecContext(f.ctx, `ALTER ROLE `+role+` NOLOGIN; SELECT pg_terminate_backend(pid) FROM pg_stat_activity WHERE application_name='test-gap-listener'`); err != nil {
		t.Fatal(err)
	}
	f.until(t, func(context.Context) (bool, error) { return !gap.Connected() && gap.Generation() != generation, nil })
	// The role cannot reconnect, so this commit's NOTIFY has no listener.
	session := f.create(t)
	select {
	case id := <-f.runtime.opened:
		t.Fatalf("disconnected listener delivered %s", id)
	default:
	}
	if _, err := f.queueStore.DB.ExecContext(f.ctx, `ALTER ROLE `+role+` LOGIN`); err != nil {
		t.Fatal(err)
	}
	f.await(t, f.runtime.opened, session)
	f.accepted(t, session)
	if gap.Generation() == generation {
		t.Fatal("listener generation did not change")
	}
}

func TestClaimErrorsRetryWithoutRescan(t *testing.T) {
	for _, sessionClaim := range []bool{true, false} {
		t.Run(fmt.Sprint(sessionClaim), func(t *testing.T) {
			f := newDeliveryFixture(t)
			f.start(t, f.listen(t, "test-claim-error-listener"))
			var session string
			if !sessionClaim {
				session = f.create(t)
				f.await(t, f.runtime.opened, session)
				f.accepted(t, session)
			}
			table, state := "dispatch", int32(store.DeliveringState)
			if sessionClaim {
				table, state = "session", int32(store.SessionInProgressState)
			}
			// A sequence increment survives the aborted transaction. The first claim
			// raises a real serialization error; a later claim can commit without any
			// intervening notification from the failed write.
			if _, err := f.queueStore.DB.ExecContext(f.ctx, `CREATE SEQUENCE test_claims;
   CREATE FUNCTION test_fail_claim() RETURNS trigger LANGUAGE plpgsql AS $$
   BEGIN IF nextval('test_claims')=1 THEN RAISE EXCEPTION 'test transient claim failure' USING ERRCODE='40001'; END IF; RETURN NEW; END $$;
   CREATE TRIGGER test_fail_claim BEFORE UPDATE ON `+table+` FOR EACH ROW WHEN (OLD.state_value IS DISTINCT FROM NEW.state_value AND NEW.state_value=`+strconv.FormatInt(int64(state), 10)+`) EXECUTE FUNCTION test_fail_claim()`); err != nil {
				t.Fatal(err)
			}
			scans := f.catalog.scans.Load()
			if sessionClaim {
				session = f.create(t)
				f.await(t, f.runtime.opened, session)
				f.accepted(t, session)
			} else {
				command := f.command(t, session)
				f.await(t, f.runtime.commands, command)
			}
			var attempts int
			if err := f.queueStore.DB.QueryRowContext(f.ctx, "SELECT last_value FROM test_claims").Scan(&attempts); err != nil || attempts != 2 {
				t.Fatalf("claim attempts: %d %v", attempts, err)
			}
			if got := f.catalog.scans.Load(); got != scans {
				t.Fatalf("claim retry depended on a full scan: %d -> %d", scans, got)
			}
		})
	}
}

func TestEnvironmentDeletionCleansQueuedWorkAndFencesReplacement(t *testing.T) {
	f := newDeliveryFixture(t)
	name := types.NamespacedName{Namespace: f.environment.GetNamespace(), Name: f.environment.GetName()}
	f.records.SetReadiness(t, name, metav1.Condition{Status: metav1.ConditionFalse, Reason: "TestReady"})
	f.until(t, func(ctx context.Context) (bool, error) {
		view, found, err := f.catalog.GetEnvironmentSnapshot(ctx, f.environment.Name)
		return found && view.Blocker != "", err
	})
	f.start(t, f.listen(t, "test-deletion-listener"))
	session := f.create(t)
	command := f.command(t, session)
	f.until(t, func(ctx context.Context) (bool, error) {
		s, err := f.queueStore.GetSession(ctx, session)
		return err == nil && s.Reason != "", err
	})
	scans := f.catalog.scans.Load()
	f.records.Remove(t, name)
	f.records.Seed(t, name, servicetest.SeedSpec{Template: "test-template", Identity: f.identity, Running: true})
	f.until(t, func(ctx context.Context) (bool, error) {
		row, err := f.queueStore.GetDispatch(ctx, command)
		return err == nil && row.State == store.FailedState && row.Reason == "sandbox_deleted" && row.EnvironmentUID == f.environment.GetUid(), err
	})
	if _, err := f.queueStore.Enqueue(f.ctx, session, f.environment.Name, f.environment.GetUid(), &commandpb.Command{CommandId: uuid.NewString(), Operation: &commandpb.Command_SubmitInput{SubmitInput: &commandpb.SubmitInput{Text: "test stale input"}}}, store.ServiceCaller{SPIFFEID: peertls.AppURI}); !errors.Is(err, store.ErrEnvironmentDeleted) {
		t.Fatalf("deleted UID admitted work: %v", err)
	}
	if got := f.catalog.scans.Load(); got != scans {
		t.Fatalf("Sandbox deletion caused a full scan: %d -> %d", scans, got)
	}
	select {
	case id := <-f.runtime.opened:
		t.Fatalf("deleted queued Session delivered: %s", id)
	default:
	}
}

func TestLeaseExpiryAndTwoReplicasPreserveHeadOrder(t *testing.T) {
	f := newDeliveryFixture(t)
	session := f.create(t)
	// Model a crashed holder with in-flight work. Both replicas' startup scans
	// see it and schedule this exact Session at the held lease's expiry.
	owner, err := f.queueStore.AcquireSessionLease(f.ctx, session)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.queueStore.SettleSession(f.ctx, session, *owner, []dispatcherpb.SessionStatus_Materialization{store.SessionWaitingState}, store.SessionInProgressState, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := f.queueStore.DB.ExecContext(f.ctx, `UPDATE session_delivery_lease SET expires_at=clock_timestamp()+interval '2 seconds' WHERE session_id=$1`, session); err != nil {
		t.Fatal(err)
	}
	first, second := f.command(t, session), f.command(t, session)
	f.start(t, f.listen(t, "test-replica-one"))
	f.start(t, f.listen(t, "test-replica-two"))
	f.await(t, f.runtime.opened, session)
	f.await(t, f.runtime.commands, first)
	f.await(t, f.runtime.commands, second)
	f.until(t, func(ctx context.Context) (bool, error) {
		d, err := f.queueStore.GetDispatch(ctx, second)
		return err == nil && d.State == store.AdmittedState, err
	})
	if got := f.catalog.scans.Load(); got != 2 {
		t.Fatalf("lease recovery rescanned inventory: %d", got)
	}
	select {
	case id := <-f.runtime.opened:
		t.Fatalf("Session materialized twice: %s", id)
	default:
	}
	select {
	case id := <-f.runtime.commands:
		t.Fatalf("command delivered twice: %s", id)
	default:
	}
}

func TestInventoryReconnectReplacesSameNameAcrossTransports(t *testing.T) {
	f := newDeliveryFixture(t)
	name := types.NamespacedName{Namespace: f.environment.GetNamespace(), Name: f.environment.GetName()}
	check := func(want string) {
		t.Helper()
		for label, source := range map[string]Source{"local": f.plane.Sessions, "tls": Remote{f.plane.Remote}} {
			var uids []string
			disconnect := errors.New("disconnect after the opening")
			err := source.Follow(f.ctx, func(frame *environmentpb.WatchEnvironmentsResponse) error {
				if item := frame.GetUpsert(); item != nil {
					uids = append(uids, item.GetUid())
				}
				if _, done := frame.GetFrame().(*environmentpb.WatchEnvironmentsResponse_CaughtUp); done {
					return disconnect
				}
				return nil
			})
			if !errors.Is(err, disconnect) || len(uids) != 1 || uids[0] != want {
				t.Fatalf("%s opening = %v, %v; want only %s", label, uids, err, want)
			}
		}
	}
	check(f.environment.GetUid())
	f.records.Remove(t, name)
	replacement := f.records.Seed(t, name, servicetest.SeedSpec{Template: "test-template", Identity: f.identity, Running: true})
	check(replacement.GetUid())
}
