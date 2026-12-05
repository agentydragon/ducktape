package servicetest

import (
	"database/sql"
	"testing"

	"github.com/agentydragon/ducktape/agentplane/environments/internal/recordstore"
	recordstoretesting "github.com/agentydragon/ducktape/agentplane/environments/internal/recordstore/testing"
	sandboxapi "github.com/agentydragon/ducktape/agentplane/sandboxes/api"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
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

// Record writes sandbox, status included, as its record. A Sandbox without a UID gets a new one; Record sets the UID
// and resource version on sandbox.
func (r Records) Record(t *testing.T, sandbox *sandboxapi.Sandbox) {
	t.Helper()
	recordstoretesting.Record(t, r.db, sandbox)
}

// WriteStatus writes sandbox's status over the record it was read as, as the Sandbox Controller does, and sets
// sandbox to the result.
func (r Records) WriteStatus(t *testing.T, sandbox *sandboxapi.Sandbox) {
	t.Helper()
	if err := r.store.WriteStatus(t.Context(), sandbox); err != nil {
		t.Fatal(err)
	}
}

// Get reads the named Sandbox's record; found reports whether there is one.
func (r Records) Get(t *testing.T, name types.NamespacedName) (sandbox *sandboxapi.Sandbox, found bool) {
	t.Helper()
	sandbox, err := r.store.Get(t.Context(), name)
	if apierrors.IsNotFound(err) {
		return nil, false
	}
	if err != nil {
		t.Fatal(err)
	}
	return sandbox, true
}

// Remove deletes the named Sandbox's record, as the Sandbox Controller does once a deleted Sandbox's teardown ends.
func (r Records) Remove(t *testing.T, name types.NamespacedName) {
	t.Helper()
	recordstoretesting.Forget(t, r.db, name)
}

// writes are where EnvironmentService and resume write r: its rows, with objects for every other kind.
func (r Records) writes(objects client.Client) recordstore.Records {
	return recordstore.Records{Objects: objects, Store: r.store, Authoritative: true}
}
