package dispatcher

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/internal/store"
	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	"github.com/agentydragon/ducktape/agentplane/policy/api/policypb"
	"github.com/agentydragon/ducktape/agentplane/policy/client/identityclaims"
	claimstesting "github.com/agentydragon/ducktape/agentplane/policy/client/identityclaims/testing"
	"github.com/agentydragon/ducktape/agentplane/policy/testing/policyservice"
	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"
	"github.com/google/uuid"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"k8s.io/apimachinery/pkg/util/sets"
)

const claimTimeout = time.Minute

// observingClaims runs hooks around the claims calls so a test can look at the database between register and commit.
type observingClaims struct {
	identityclaims.Claims
	onRegister func()
	registers  int
}

func (o *observingClaims) Register(ctx context.Context, identity auth.Identity, claimKey string) error {
	o.registers++
	if o.onRegister != nil {
		o.onRegister()
	}
	return o.Claims.Register(ctx, identity, claimKey)
}

type claimsFixture struct {
	service     *Service
	store       *store.Store
	inventory   *authorityInventory
	environment EnvironmentSnapshot
	identity    auth.Identity
	claims      *SessionClaims
	observed    *observingClaims
}

// newClaimsFixture serves a Service whose Environment runs as identity, with claims over client.
func newClaimsFixture(t *testing.T, client identityclaims.Claims, identity auth.Identity) *claimsFixture {
	t.Helper()
	queueStore := testStore(t, 3)
	environment := EnvironmentSnapshot{Name: "claims-target", UID: uuid.NewString()}
	inventory := &authorityInventory{snapshot: environment, identity: &identitypb.Identity{Name: identity.Name, Uid: identity.UID}}
	observed := &observingClaims{Claims: client}
	claims := NewSessionClaims(observed, queueStore, claimTimeout, claimTimeout)
	service := &Service{IdentityNames: identityNames(inventory.identity), Store: queueStore, DispatcherServices: sets.New(peertls.AppURI), Environments: inventory, Claims: claims}
	return &claimsFixture{service: service, store: queueStore, inventory: inventory, environment: environment, identity: identity, claims: claims, observed: observed}
}

func (f *claimsFixture) create(t *testing.T, sessionID string) error {
	t.Helper()
	_, err := f.service.CreateSession(admitted(t), nativeCreateRequest(sessionID, f.environment.UID, &identitypb.Identity{Name: f.identity.Name, Uid: f.identity.UID}))
	return err
}

func (f *claimsFixture) sessionExists(t *testing.T, sessionID string) bool {
	t.Helper()
	_, err := f.store.GetSession(t.Context(), sessionID)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		t.Fatal(err)
	}
	return err == nil
}

func claimKeys(claims []identityclaims.Claim) []string {
	var keys []string
	for _, claim := range claims {
		keys = append(keys, claim.Key)
	}
	return keys
}

func requireClaimKeys(t *testing.T, fake *claimstesting.Fake, want ...string) {
	t.Helper()
	if got := claimKeys(fake.Claims()); len(got) != len(want) || (len(want) == 1 && got[0] != want[0]) {
		t.Fatalf("claims held = %v, want %v", got, want)
	}
}

func TestCreateSessionRegistersTheClaimBeforeTheCommitAndRetriesDoNotDoubleRegister(t *testing.T) {
	fake := claimstesting.New()
	identity := fake.CreateIdentity("claimed-identity")
	f := newClaimsFixture(t, fake, identity)
	sessionID := uuid.NewString()
	f.observed.onRegister = func() {
		if f.sessionExists(t, sessionID) {
			t.Error("the claim was registered after the Session committed")
		}
	}
	if err := f.create(t, sessionID); err != nil {
		t.Fatal(err)
	}
	f.observed.onRegister = nil
	requireClaimKeys(t, fake, sessionID)
	if err := fake.DeleteIdentity(identity); !errors.Is(err, claimstesting.ErrClaimed) {
		t.Fatalf("DeleteIdentity while the Session is open = %v, want ErrClaimed", err)
	}

	// An exact retry finds the committed Session and registers nothing; a retry that raced the first (modeled by
	// calling Bind again) registers the same claim again, which is idempotent.
	registers := f.observed.registers
	if err := f.create(t, sessionID); err != nil || f.observed.registers != registers {
		t.Fatalf("retry = %v with %d new registrations, want none", err, f.observed.registers-registers)
	}
	if _, err := f.claims.Bind(t.Context(), &identitypb.Identity{Name: identity.Name, Uid: identity.UID}, sessionID,
		func(ctx context.Context) (*store.Session, error) { return f.store.GetSession(ctx, sessionID) }); err != nil {
		t.Fatal(err)
	}
	requireClaimKeys(t, fake, sessionID)
}

func TestCreateSessionReleasesTheClaimWhenTheCommitFails(t *testing.T) {
	fake := claimstesting.New()
	identity := fake.CreateIdentity("claimed-identity")
	f := newClaimsFixture(t, fake, identity)
	// The Environment changes Identity after the claim is registered, so the commit's own check refuses the Session.
	f.observed.onRegister = func() {
		f.inventory.mu.Lock()
		defer f.inventory.mu.Unlock()
		f.inventory.identity = &identitypb.Identity{Name: "replacement", Uid: uuid.NewString()}
	}
	sessionID := uuid.NewString()
	if err := f.create(t, sessionID); status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("CreateSession with a failing commit = %v, want FailedPrecondition", err)
	}
	if f.sessionExists(t, sessionID) {
		t.Fatal("a failed commit left a Session")
	}
	requireClaimKeys(t, fake)
	if err := fake.DeleteIdentity(identity); err != nil {
		t.Fatalf("DeleteIdentity after the failed create = %v, want it released", err)
	}
}

func TestCreateSessionKeepsTheClaimWhenTheSessionExistsAfterAFailedCommit(t *testing.T) {
	fake := claimstesting.New()
	identity := fake.CreateIdentity("claimed-identity")
	f := newClaimsFixture(t, fake, identity)
	sessionID := uuid.NewString()
	if err := f.create(t, sessionID); err != nil {
		t.Fatal(err)
	}
	// A commit that reports failure although the Session committed (a lost answer) must not drop the claim.
	if _, err := f.claims.Bind(t.Context(), &identitypb.Identity{Name: identity.Name, Uid: identity.UID}, sessionID,
		func(context.Context) (*store.Session, error) { return nil, errors.New("answer lost") }); err == nil {
		t.Fatal("Bind hid the commit's error")
	}
	requireClaimKeys(t, fake, sessionID)
}

func TestCreateSessionRefusesADeadIdentityIncarnation(t *testing.T) {
	fake := claimstesting.New()
	identity := fake.CreateIdentity("claimed-identity")
	f := newClaimsFixture(t, fake, identity)
	if err := fake.DeleteIdentity(identity); err != nil {
		t.Fatal(err)
	}
	sessionID := uuid.NewString()
	if err := f.create(t, sessionID); status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("CreateSession on a dead incarnation = %v, want FailedPrecondition", err)
	}
	if f.sessionExists(t, sessionID) {
		t.Fatal("a refused bind left a Session")
	}
}

func TestCreateSessionFailsClosedWhenPolicyServiceIsUnavailableAndUnrelatedWorkContinues(t *testing.T) {
	fake := claimstesting.New()
	identity := fake.CreateIdentity("claimed-identity")
	f := newClaimsFixture(t, fake, identity)
	existing := uuid.NewString()
	if err := f.create(t, existing); err != nil {
		t.Fatal(err)
	}
	fake.SetUnavailable(true)
	refused := uuid.NewString()
	if err := f.create(t, refused); status.Code(err) != codes.Unavailable {
		t.Fatalf("CreateSession while PolicyService is unavailable = %v, want Unavailable", err)
	}
	if f.sessionExists(t, refused) {
		t.Fatal("a bind refused for lack of a claim left a Session")
	}
	// Reads of other Sessions, and the retry of a committed create (which needs no claim), are unaffected.
	if err := f.create(t, existing); err != nil {
		t.Fatalf("retry of a committed create while PolicyService is unavailable = %v", err)
	}
	if _, err := f.store.GetSession(t.Context(), existing); err != nil {
		t.Fatal(err)
	}
}

func TestSyncDropsAClaimWhoseCommitNeverHappenedAndRestoresAMissingOne(t *testing.T) {
	fake := claimstesting.New()
	identity := fake.CreateIdentity("claimed-identity")
	f := newClaimsFixture(t, fake, identity)
	open := uuid.NewString()
	if err := f.create(t, open); err != nil {
		t.Fatal(err)
	}
	// A crash between register and commit leaves a claim for a Session that does not exist.
	orphan := uuid.NewString()
	if err := fake.Register(t.Context(), identity, orphan); err != nil {
		t.Fatal(err)
	}
	if got := len(fake.Claims()); got != 2 {
		t.Fatalf("setup: %d claims, want 2", got)
	}
	if err := f.claims.Sync(t.Context()); err != nil {
		t.Fatal(err)
	}
	requireClaimKeys(t, fake, open)

	// A missed registration (or a claim swept from under an open Session) is restored.
	if err := fake.Release(t.Context(), identity.UID, open); err != nil {
		t.Fatal(err)
	}
	if err := f.claims.Sync(t.Context()); err != nil {
		t.Fatal(err)
	}
	requireClaimKeys(t, fake, open)
}

func TestDetachedInputRetainsClaimThroughSyncUntilClose(t *testing.T) {
	fake := claimstesting.New()
	identity := fake.CreateIdentity("claimed-identity")
	f := newClaimsFixture(t, fake, identity)
	id := uuid.NewString()
	ctx := t.Context()
	if err := f.create(t, id); err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.DB.ExecContext(ctx, "UPDATE session_record SET environment_deleted_at=now(), retain_detached_input=true WHERE session_id=$1", id); err != nil {
		t.Fatal(err)
	}
	worker := &DeliveryWorker{Store: f.store, Claims: f.claims}
	if err := worker.endEnvironment(ctx, f.environment.UID); err != nil {
		t.Fatal(err)
	}
	requireClaimKeys(t, fake, id)
	if err := f.claims.Sync(ctx); err != nil {
		t.Fatal(err)
	}
	requireClaimKeys(t, fake, id)
	if _, err := f.store.CloseSession(ctx, id, testStoreCaller()); err != nil {
		t.Fatal(err)
	}
	if err := f.claims.Sync(ctx); err != nil {
		t.Fatal(err)
	}
	requireClaimKeys(t, fake)
}

func TestEndingTheEnvironmentReleasesItsSessionsClaims(t *testing.T) {
	fake := claimstesting.New()
	identity := fake.CreateIdentity("claimed-identity")
	f := newClaimsFixture(t, fake, identity)
	if err := f.create(t, uuid.NewString()); err != nil {
		t.Fatal(err)
	}
	worker := &DeliveryWorker{Store: f.store, Claims: f.claims}
	if err := worker.endEnvironment(t.Context(), f.environment.UID); err != nil {
		t.Fatal(err)
	}
	requireClaimKeys(t, fake)
	if err := fake.DeleteIdentity(identity); err != nil {
		t.Fatalf("DeleteIdentity after the Environment ended its Sessions = %v", err)
	}
	// The ended Session is no longer open: a sync lists nothing.
	if open, err := f.store.ListOpenSessionClaims(t.Context()); err != nil || len(open) != 0 {
		t.Fatalf("open Sessions after EndEnvironment = %v, %v", open, err)
	}
}

// TestSessionClaimsAgainstThePolicyServiceDatabase holds the logic above to the real backend: a claim made through
// CreateSession blocks DeleteIdentity until the Environment's Sessions end.
func TestSessionClaimsAgainstThePolicyServiceDatabase(t *testing.T) {
	const namespace = "claims-policy"
	peer := policyservice.ServeClaimOwner(t, namespace, peertls.SessionsURI, "session")
	connection, err := peer.Dial()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = connection.Close() })
	policy := policypb.NewPolicyServiceClient(connection)
	created, err := policy.CreateIdentity(t.Context(), &policypb.CreateIdentityRequest{Name: "database-claimed", Description: "Session claims test"})
	if err != nil {
		t.Fatal(err)
	}
	identity := auth.Identity{Name: "database-claimed", UID: created.GetIdentity().GetIdentity().GetUid()}
	f := newClaimsFixture(t, identityclaims.NewClient(policy), identity)
	deleteIdentity := func() error {
		_, err := policy.DeleteIdentity(t.Context(), &policypb.DeleteIdentityRequest{Namespace: namespace, Name: identity.Name, Uid: identity.UID})
		return err
	}

	if err := f.create(t, uuid.NewString()); err != nil {
		t.Fatal(err)
	}
	if err := f.claims.Sync(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := deleteIdentity(); status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("DeleteIdentity while a Session is open = %v, want FailedPrecondition", err)
	}
	worker := &DeliveryWorker{Store: f.store, Claims: f.claims}
	if err := worker.endEnvironment(t.Context(), f.environment.UID); err != nil {
		t.Fatal(err)
	}
	if err := deleteIdentity(); err != nil {
		t.Fatalf("DeleteIdentity after the Session ended = %v", err)
	}
}
