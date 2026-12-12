package dispatcher

import (
	"testing"

	"github.com/agentydragon/ducktape/agentplane/environments/testing/servicetest"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	policyservicetesting "github.com/agentydragon/ducktape/agentplane/policy_controller/testing/policyservice"
	environmentlifecyclepb "github.com/agentydragon/ducktape/agentplane/proto/environmentlifecyclepb"
	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"
	sessionpb "github.com/agentydragon/ducktape/agentplane/proto/session"
	sandboxapi "github.com/agentydragon/ducktape/agentplane/sandboxes/api"
	"github.com/agentydragon/ducktape/agentplane/session_dispatcher/dispatcher/wake"
	"github.com/agentydragon/ducktape/agentplane/session_dispatcher/internal/store"
	"github.com/google/uuid"
	"google.golang.org/protobuf/proto"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

func TestActionAttributedSendUsesActionsBrokerForIdleSuspendedSandbox(t *testing.T) {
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
			policy := policyservicetesting.New(t, objects, namespace, peertls.SessionDispatcherURI)
			created := policy.CreateIdentityAndWait(t, "fake-action-owner")
			identity := &identitypb.Identity{Name: created.Name, Uid: created.UID}
			const generation = int64(19)
			idle := sandboxapi.SuspendedByIdle
			sandbox := &sandboxapi.Sandbox{
				ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: "fake-action-sandbox"},
				Spec: sandboxapi.SandboxSpec{
					Template: "fake-template", Running: true, WakeOnSend: true, WakeGeneration: generation,
					Identity: &sandboxapi.IdentityRef{Name: identity.GetName(), UID: identity.GetUid()},
				},
				Status: sandboxapi.SandboxStatus{
					OperatingMode:             sandboxapi.OperatingModeSuspended,
					StopStage:                 sandboxapi.StopStageStopped,
					SuspendedBy:               &idle,
					SuspendedAtWakeGeneration: proto.Int64(generation),
				},
			}
			records := servicetest.NewRecords(t)
			records.Record(t, sandbox)

			queueStore := testStore(t, 3)
			var wakeServiceCallers []string
			if tc.broker {
				wakeServiceCallers = []string{peertls.ActionsURI}
			}
			manager, err := wake.NewManager(servicetest.Sessions(t, namespace, objects, policy, records, wakeServiceCallers), namespace, queueStore)
			if err != nil {
				t.Fatal(err)
			}

			sessionID, commandID := uuid.NewString(), uuid.NewString()
			spec := &sessionpb.SessionSpec{}
			testPlacement(spec, sandbox.Name, string(sandbox.UID))
			caller := store.IdentityCaller{
				Identity: identity,
				Proof: store.IdentityServiceDelegation{
					ActorSPIFFEID: peertls.ActionsURI,
					Action:        store.ActionCorrelation{RequestID: "fake-action-request", ExecutionID: "fake-action-execution"},
				},
			}
			if _, err := createSessionForCaller(queueStore, ctx, sessionID, sandbox.Name, string(sandbox.UID), spec, nil,
				identity, caller); err != nil {
				t.Fatal("create Action-owned Session:", err)
			}
			row, err := queueStore.Enqueue(ctx, sessionID, sandbox.Name, string(sandbox.UID),
				input(commandID, "fake action send"), caller)
			if err != nil {
				t.Fatal("enqueue Action-attributed send:", err)
			}
			owner := claimSessionOwner(t, queueStore, sessionID)
			worker := &DeliveryWorker{Store: queueStore, Wake: manager}
			worker.init()
			t.Cleanup(worker.queue.ShutDown)
			ready, err := worker.prepareDispatch(ctx, row, SandboxSnapshot{
				Namespace: namespace, Name: sandbox.Name, UID: string(sandbox.UID),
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
			current, found := records.Get(t, types.NamespacedName{Namespace: namespace, Name: sandbox.Name})
			if !found {
				t.Fatal("the Sandbox's record is gone")
			}
			if tc.wantWake {
				if stored.WakeAssessment.GetState() != environmentlifecyclepb.WakeState_WAKE_STATE_REQUESTED ||
					current.Spec.WakeGeneration != generation+1 || !current.Spec.Running {
					t.Fatalf("Action broker did not wake Sandbox: assessment=%+v spec=%+v", stored.WakeAssessment, current.Spec)
				}
				if stored.WakeAssessment.GetReason() != environmentlifecyclepb.WakeReason_WAKE_REASON_ALLOWED_WAKE_BROKER {
					t.Fatalf("Action broker assessment reason = %v, want allowed broker", stored.WakeAssessment.GetReason())
				}
			} else if stored.WakeAssessment.GetState() != environmentlifecyclepb.WakeState_WAKE_STATE_DENIED ||
				stored.WakeAssessment.GetReason() != environmentlifecyclepb.WakeReason_WAKE_REASON_CALLER_NOT_AUTHORIZED ||
				current.Spec.WakeGeneration != generation {
				t.Fatalf("unconfigured Action broker was not denied: assessment=%+v spec=%+v", stored.WakeAssessment, current.Spec)
			}
		})
	}
}
