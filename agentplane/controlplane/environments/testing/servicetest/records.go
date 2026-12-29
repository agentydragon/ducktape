package servicetest

import (
	"database/sql"
	"testing"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/client/observedstate"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/environmentapi"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/recordstore"
	recordstoretesting "github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/recordstore/testing"
	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
)

// RunTests runs a test binary's tests with the PostgreSQL that NewRecords clones databases from; call it from
// TestMain. It wraps recordstoretesting.RunTests, which tests outside Environments cannot import.
func RunTests(run func() int) int {
	return recordstoretesting.RunTests(run)
}

// Records are the Environment records of the EnvironmentServices a test serves: rows in a database of the test's own, as
// Environments keeps them. Tests stand in for the Environment Controller through them.
type Records struct {
	store *recordstore.Store
	db    *sql.DB
}

// NewRecords holds the test's Environment records. Its test binary calls RunTests from TestMain.
func NewRecords(t *testing.T) Records {
	t.Helper()
	store, db := recordstoretesting.Listening(t)
	return Records{store: store, db: db}
}

// SeedSpec supplies the desired and observed state an Environment fixture starts with.
type SeedSpec struct {
	Identity           *identitypb.Identity
	Running            bool
	WakeOnSend         bool
	IdleWakeGeneration *int64
}

// Seed writes an Environment for a test standing in for the Environment Controller.
func (r Records) Seed(t *testing.T, name types.NamespacedName, spec SeedSpec) *identitypb.EnvironmentTarget {
	t.Helper()
	podSpec := recordstoretesting.NewPodSpec(t, r.store, name.Namespace)
	backend, err := environmentapi.ParseBackend(podSpec)
	if err != nil {
		t.Fatal(err)
	}
	environment := &environmentapi.Environment{
		Namespace: name.Namespace, Name: name.Name,
		Spec: environmentapi.EnvironmentSpec{
			WorkspaceVolumeUID: podSpec.GetWorkspace().GetVolumeUid(), HarnessStoreUID: podSpec.GetHarnessStoreUid(), Backend: backend,
			Running: spec.Running, WakeOnSend: spec.WakeOnSend,
			Identity: &environmentapi.IdentityRef{Name: spec.Identity.GetName(), UID: spec.Identity.GetUid()},
		},
	}
	if generation := spec.IdleWakeGeneration; generation != nil {
		environment.Spec.WakeGeneration = *generation
	}
	if err := r.store.Create(t.Context(), environment); err != nil {
		t.Fatal(err)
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

func (r Records) get(t *testing.T, name types.NamespacedName) *environmentapi.Environment {
	t.Helper()
	environment, err := r.store.Get(t.Context(), name)
	if err != nil {
		t.Fatal(err)
	}
	return environment
}

// Remove deletes the named Environment's record, as the Environment Controller does once a deleted Environment's teardown ends.
func (r Records) Remove(t *testing.T, name types.NamespacedName) {
	t.Helper()
	recordstoretesting.Forget(t, r.db, name)
}

// writes are where EnvironmentService and resume write r: its rows.
func (r Records) writes() recordstore.Records {
	return recordstore.Records{Store: r.store}
}
