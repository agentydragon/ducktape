package dispatcher

import (
	"testing"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/api/environmentpb"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/testing/servicetest"
	"github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/dispatcher/wake"
	"github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/internal/store"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	policyservicetesting "github.com/agentydragon/ducktape/agentplane/policy/testing/policyservice"
	environmentlifecyclepb "github.com/agentydragon/ducktape/agentplane/proto/environmentlifecyclepb"
	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"
	sessionpb "github.com/agentydragon/ducktape/agentplane/proto/session"
	"github.com/google/uuid"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

func TestActionAttributedSendUsesActionsBrokerForIdleSuspendedEnvironment(t *testing.T) {
	for _, tc := range []struct {
		name     string
		broker   bool
		wantWake bool
	}{
		{name: "broker configured", broker: true, wantWake: true},
		{name: "broker absent", wantWake: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			scheme := runtime.NewScheme()
			if err := corev1.AddToScheme(scheme); err != nil {
				t.Fatal(err)
			}
			// The wake reads only the Sandbox's record and Identity; no Pod or ServiceAccount exists here.
			objects := fake.NewClientBuilder().WithScheme(scheme).Build()
			ctx := t.Context()
			namespace := "fake-action-wake-" + uuid.NewString()[:8]
			policy := policyservicetesting.New(t, namespace, peertls.SessionDispatcherURI)
			created := policy.CreateIdentityAndWait(t, "fake-action-owner")
			identity := &identitypb.Identity{Name: created.Name, Uid: created.UID}
			generation := int64(19)
			records := servicetest.NewRecords(t)
			records.SeedTemplate(t, "fake-template")
			seeded := records.Seed(t, types.NamespacedName{Namespace: namespace, Name: "fake-action-sandbox"},
				servicetest.SeedSpec{
					Template: "fake-template", Identity: identity,
					Running: true, WakeOnSend: true, IdleWakeGeneration: &generation,
				})

			queueStore := testStore(t, 3)
			var wakeServiceCallers []string
			if tc.broker {
				wakeServiceCallers = []string{peertls.ActionsURI}
			}
			plane := servicetest.NewControlPlane(t, namespace, objects, policy, records, wakeServiceCallers)
			environment := plane.Sessions
			if _, err := plane.App.WakeEnvironment(ctx, &environmentpb.WakeEnvironmentRequest{EnvironmentUid: seeded.GetUid(), ExpectedWakeGeneration: generation, Requester: &environmentpb.WakeEnvironmentRequest_ServiceSpiffeId{ServiceSpiffeId: peertls.AppURI}}); status.Code(err) != codes.PermissionDenied {
				t.Fatalf("App executing a wake: %v", err)
			}
			beforeResponse, err := plane.Remote.GetEnvironment(ctx, &environmentpb.GetEnvironmentRequest{EnvironmentUid: seeded.GetUid()})
			before := beforeResponse.GetEnvironment()
			if err != nil || before.GetActions().GetWakeGeneration() != generation {
				t.Fatalf("after denied wake: %v %v", before, err)
			}
			// This fixture uses separate databases, so exercise the remote reservation protocol.
			manager, err := wake.NewManager(plane.Remote, namespace, queueStore)
			if err != nil {
				t.Fatal(err)
			}

			sessionID, commandID := uuid.NewString(), uuid.NewString()
			spec := &sessionpb.SessionSpec{}
			testPlacement(spec, seeded.Name, seeded.GetUid())
			caller := store.IdentityCaller{
				Identity: identity,
				Proof: store.IdentityServiceDelegation{
					ActorSPIFFEID: peertls.ActionsURI,
					Action:        store.ActionCorrelation{RequestID: uuid.NewString(), ExecutionID: uuid.NewString()},
				},
			}
			if _, err := createSessionForCaller(queueStore, ctx, sessionID, seeded.Name, seeded.GetUid(), spec, nil,
				identity, caller); err != nil {
				t.Fatal("create Action-owned Session:", err)
			}
			row, err := queueStore.Enqueue(ctx, sessionID, seeded.Name, seeded.GetUid(),
				input(commandID, "fake action send"), caller)
			if err != nil {
				t.Fatal("enqueue Action-attributed send:", err)
			}
			owner := claimSessionOwner(t, queueStore, sessionID)
			worker := &DeliveryWorker{Store: queueStore, Wake: manager}
			worker.init()
			t.Cleanup(worker.queue.ShutDown)
			ready, err := worker.prepareDispatch(ctx, row, EnvironmentSnapshot{
				Namespace: namespace, Name: seeded.Name, UID: seeded.GetUid(),
				Incarnation: "fake-old-incarnation", Blocker: "sandbox_suspended", WakeOnSend: true,
				WakeGeneration: generation,
			}, owner)
			if err != nil || ready {
				t.Fatalf("prepare Action-attributed send: ready=%v error=%v", ready, err)
			}

			stored, err := queueStore.GetDispatch(ctx, commandID)
			if err != nil {
				t.Fatal("read wake assessment:", err)
			}
			current, err := environment.GetEnvironment(ctx, &environmentpb.GetEnvironmentRequest{EnvironmentUid: seeded.GetUid()})
			if err != nil {
				t.Fatal(err)
			}
			if tc.wantWake {
				if stored.WakeAssessment.GetState() != environmentlifecyclepb.WakeState_WAKE_STATE_REQUESTED ||
					current.GetActions().GetWakeGeneration() != generation+1 || !current.GetConfiguration().GetRunning() {
					t.Fatalf("Action broker did not wake Sandbox: assessment=%+v environment=%v", stored.WakeAssessment, current)
				}
				if stored.WakeAssessment.GetReason() != environmentlifecyclepb.WakeReason_WAKE_REASON_ALLOWED_WAKE_BROKER {
					t.Fatalf("Action broker assessment reason = %v, want allowed broker", stored.WakeAssessment.GetReason())
				}
			} else if stored.WakeAssessment.GetState() != environmentlifecyclepb.WakeState_WAKE_STATE_DENIED ||
				stored.WakeAssessment.GetReason() != environmentlifecyclepb.WakeReason_WAKE_REASON_CALLER_NOT_AUTHORIZED ||
				current.GetActions().GetWakeGeneration() != generation {
				t.Fatalf("unconfigured Action broker was not denied: assessment=%+v environment=%v", stored.WakeAssessment, current)
			}
		})
	}
}
