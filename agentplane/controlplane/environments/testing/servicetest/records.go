package servicetest

import (
	"database/sql"
	"testing"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/api/environmentpb"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/client/observedstate"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/environmentapi"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/recordstore"
	recordstoretesting "github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/recordstore/testing"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/templatespec"
	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"
	"google.golang.org/protobuf/proto"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
)

// RunTests runs a test binary's tests with the PostgreSQL that NewRecords clones databases from; call it from
// TestMain. It wraps recordstoretesting.RunTests, which tests outside Environments cannot import.
func RunTests(run func() int) int {
	return recordstoretesting.RunTests(run)
}

// Records are the Sandbox records of the EnvironmentServices a test serves: rows in a database of the test's own, as
// Environments keeps them. Tests stand in for the Sandbox Controller through them.
type Records struct {
	store *recordstore.Store
	db    *sql.DB
}

// NewRecords holds the test's Sandbox records. Its test binary calls RunTests from TestMain.
func NewRecords(t *testing.T) Records {
	t.Helper()
	store, db := recordstoretesting.Listening(t)
	return Records{store: store, db: db}
}

// SeedTemplate creates the Pod template a fixture's Environments start from.
func (r Records) SeedTemplate(t *testing.T, name string) {
	t.Helper()
	spec := &templatespec.EnvironmentTemplateSpec{
		Pod: &corev1.PodTemplateSpec{Spec: corev1.PodSpec{
			Containers: []corev1.Container{{Name: "test", Image: "test.invalid/runner"}},
		}},
		StateVolume: templatespec.StateVolume{Name: "state", Layout: templatespec.VolumeLayout{Type: templatespec.DirectoryTree}},
	}
	if _, err := r.store.CreateTemplate(t.Context(), name, spec, nil); err != nil {
		t.Fatal(err)
	}
}

// SeedSpec supplies the desired and observed state an Environment fixture starts with.
type SeedSpec struct {
	Template           string
	Identity           *identitypb.Identity
	Running            bool
	WakeOnSend         bool
	IdleWakeGeneration *int64
}

// Seed writes an Environment for a test standing in for the Sandbox Controller.
func (r Records) Seed(t *testing.T, name types.NamespacedName, spec SeedSpec) *identitypb.EnvironmentTarget {
	t.Helper()
	environment := &environmentapi.Environment{
		Namespace: name.Namespace, Name: name.Name,
		Spec: environmentapi.EnvironmentSpec{
			Template: spec.Template, Running: spec.Running, WakeOnSend: spec.WakeOnSend,
			Identity: &environmentapi.IdentityRef{Name: spec.Identity.GetName(), UID: spec.Identity.GetUid()},
		},
	}
	if generation := spec.IdleWakeGeneration; generation != nil {
		environment.Spec.WakeGeneration = *generation
	}
	if err := r.store.Create(t.Context(), environment); err != nil {
		t.Fatal(err)
	}
	if environment.Spec.TemplateUID == "" {
		t.Fatalf("seed Environment %s: template %q was not seeded", name, spec.Template)
	}
	if generation := spec.IdleWakeGeneration; generation != nil {
		environment.Status = environmentapi.EnvironmentStatus{
			OperatingMode:             environmentapi.OperatingModeSuspended,
			StopStage:                 observedstate.StopStageStopped,
			SuspendedBy:               new(observedstate.SuspendedByIdle),
			SuspendedAtWakeGeneration: generation,
		}
		if err := r.store.WriteStatus(t.Context(), environment); err != nil {
			t.Fatal(err)
		}
	}
	return &identitypb.EnvironmentTarget{Namespace: environment.Namespace, Name: environment.Name, Uid: string(environment.UID)}
}

// SeedLaunch records an Actions launch from before callers had to supply storage UIDs.
// Its Environment has a pinned store but its immutable request omits the allocation.
func (r Records) SeedLaunch(t *testing.T, namespace, actor string, request *environmentpb.CreateEnvironmentRequest) {
	t.Helper()
	env := &environmentapi.Environment{
		Namespace: namespace, Name: request.GetName(),
		Spec: environmentapi.EnvironmentSpec{
			Template: request.GetTemplate(), Running: true,
			Identity:  &environmentapi.IdentityRef{Name: request.GetName(), UID: request.GetActingIdentityUid()},
			InboxTags: request.GetInboxTags(), WakeOnSend: request.GetWakeOnSend(),
			HarnessStoreUID: recordstoretesting.HarnessStore(t, r.store, namespace),
		},
	}
	if idle := request.GetIdleSuspendAfter(); idle != nil {
		env.Spec.IdleSuspendAfter = &metav1.Duration{Duration: idle.AsDuration()}
	}
	if err := r.writes().CreateWithReceipt(t.Context(), env, actor, request); err != nil {
		t.Fatal(err)
	}
}

// SetReadiness records the controller's Ready condition.
func (r Records) SetReadiness(t *testing.T, name types.NamespacedName, condition metav1.Condition) {
	t.Helper()
	environment := r.get(t, name)
	condition.Type = environmentapi.ConditionReady
	meta.SetStatusCondition(&environment.Status.Conditions, condition)
	if err := r.store.WriteStatus(t.Context(), environment); err != nil {
		t.Fatal(err)
	}
}

// CreateIntent returns the Environment owner's receipt for replaying a launch.
func (r Records) CreateIntent(t *testing.T, name types.NamespacedName) (string, *environmentpb.CreateEnvironmentRequest) {
	t.Helper()
	var actor string
	var wire []byte
	var request environmentpb.CreateEnvironmentRequest
	if err := r.db.QueryRowContext(t.Context(), "SELECT creator_spiffe_id, request_proto FROM environment_create_receipt WHERE environment_uid=$1", string(r.get(t, name).UID)).Scan(&actor, &wire); err != nil {
		t.Fatal(err)
	}
	if err := proto.Unmarshal(wire, &request); err != nil {
		t.Fatal(err)
	}
	return actor, &request
}

func (r Records) get(t *testing.T, name types.NamespacedName) *environmentapi.Environment {
	t.Helper()
	environment, err := r.store.Get(t.Context(), name)
	if err != nil {
		t.Fatal(err)
	}
	return environment
}

// Remove deletes the named Sandbox's record, as the Sandbox Controller does once a deleted Sandbox's teardown ends.
func (r Records) Remove(t *testing.T, name types.NamespacedName) {
	t.Helper()
	recordstoretesting.Forget(t, r.db, name)
}

// writes are where EnvironmentService and resume write r: its rows.
func (r Records) writes() recordstore.Records {
	return recordstore.Records{Store: r.store}
}
