package connections

import (
	"context"
	"errors"
	"testing"

	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	pb "github.com/agentydragon/ducktape/agentplane/mcp_edge/api/connection_servicepb"
	"github.com/agentydragon/ducktape/agentplane/mcp_edge/internal/sqlcdb"
	"github.com/agentydragon/ducktape/agentplane/policy/client/identityclaims"
	claimstesting "github.com/agentydragon/ducktape/agentplane/policy/client/identityclaims/testing"
	"github.com/google/uuid"
	"google.golang.org/grpc/codes"
)

// hookedClaims runs afterRegister once each Register has succeeded, while the Connection's row is still uncommitted.
type hookedClaims struct {
	*claimstesting.Fake
	afterRegister func()
}

func (h hookedClaims) Register(ctx context.Context, identity auth.Identity, claimKey string) error {
	if err := h.Fake.Register(ctx, identity, claimKey); err != nil {
		return err
	}
	if h.afterRegister != nil {
		h.afterRegister()
	}
	return nil
}

// claimed is a service with claims on, over a PolicyService fake that holds two live Identities.
type claimed struct {
	*served
	fake *claimstesting.Fake
	a, b auth.Identity
}

func serveClaimed(t *testing.T, afterRegister func(*claimed)) *claimed {
	t.Helper()
	c := &claimed{fake: claimstesting.New()}
	c.a, c.b = c.fake.CreateIdentity("test-claimed-a"), c.fake.CreateIdentity("test-claimed-b")
	hooked := hookedClaims{Fake: c.fake}
	if afterRegister != nil {
		hooked.afterRegister = func() { afterRegister(c) }
	}
	c.served = serveWithClaims(t, NewClaimer(hooked, callDeadline))
	c.identities.live(c.a, c.b)
	return c
}

// bindClaimed is a Connection bound to the Identity whose claim is held, as a committed bind leaves it.
func (c *claimed) bindClaimed(t *testing.T, identity auth.Identity) uuid.UUID {
	t.Helper()
	id := uuid.MustParse(c.active(t, "test-claimed", identity).GetId())
	if err := c.fake.Register(t.Context(), identity, id.String()); err != nil {
		t.Fatal(err)
	}
	return id
}

func (c *claimed) rebindTo(t *testing.T, id uuid.UUID, identity auth.Identity) error {
	t.Helper()
	_, err := c.client.RebindConnection(as(t, testOperator), &pb.RebindConnectionRequest{
		ConnectionId: id.String(), ExpectedVersion: 1, IdentityUid: &identity.UID,
	})
	return err
}

func (c *claimed) wantClaims(t *testing.T, want ...identityclaims.Claim) {
	t.Helper()
	got := c.fake.Claims()
	if len(got) != len(want) {
		t.Fatalf("claims = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("claims = %v, want %v", got, want)
		}
	}
}

func (c *claimed) boundIdentity(t *testing.T, id uuid.UUID) *auth.Identity {
	t.Helper()
	var name *string
	var uid *uuid.UUID
	if err := c.db.QueryRowContext(context.Background(), `
		SELECT bound_identity_name, bound_identity_uid FROM external_connection WHERE id = $1`, id).Scan(&name, &uid); err != nil {
		t.Error(err)
		return nil
	}
	identity, err := identityFromColumns(name, uid)
	if err != nil {
		t.Error(err)
	}
	if identity != nil {
		// The row is stored by UID alone; resolve the display name.
		for _, live := range c.identities.identities {
			if live.UID == identity.UID {
				identity.Name = live.Name
			}
		}
	}
	return identity
}

func TestARebindClaimsTheNewIncarnationBeforeCommittingAndReleasesTheOldOneAfter(t *testing.T) {
	var id uuid.UUID
	var observed bool
	c := serveClaimed(t, func(c *claimed) {
		// The new claim exists, the row still names the old Identity, and no sync can start meanwhile.
		bound := c.boundIdentity(t, id)
		observed = bound != nil && *bound == c.a && len(c.fake.Claims()) == 2 && !c.store.claims.syncMu.TryLock()
	})
	id = c.bindClaimed(t, c.a)
	if err := c.rebindTo(t, id, c.b); err != nil {
		t.Fatal(err)
	}
	if !observed {
		t.Error("the new claim was not held before the row committed, or a sync could start between the two")
	}
	c.wantClaims(t, identityclaims.Claim{Identity: c.b, Key: id.String()})
	if err := c.fake.DeleteIdentity(c.a); err != nil {
		t.Errorf("the Identity the Connection left is still claimed: %v", err)
	}
	if err := c.fake.DeleteIdentity(c.b); !errors.Is(err, claimstesting.ErrClaimed) {
		t.Errorf("deleting the bound Identity = %v, want it refused", err)
	}
}

func TestAFailedCommitReleasesTheClaimItRegistered(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	c := serveClaimed(t, func(*claimed) { cancel() })
	id := c.bindClaimed(t, c.a)
	if _, err := c.store.rebind(ctx, id, 1, c.b); err == nil {
		t.Fatal("the rebind committed although its context ended after the claim")
	}
	if bound := c.boundIdentity(t, id); bound == nil || *bound != c.a {
		t.Errorf("the row names %v after a failed rebind", bound)
	}
	c.wantClaims(t, identityclaims.Claim{Identity: c.a, Key: id.String()})
}

func TestARebindToAnIncarnationThatIsGoneIsRefusedAndLeavesTheRow(t *testing.T) {
	c := serveClaimed(t, nil)
	id := c.bindClaimed(t, c.a)
	// The view the picker reads is stale: PolicyService has deleted b already.
	if err := c.fake.DeleteIdentity(c.b); err != nil {
		t.Fatal(err)
	}
	wantCode(t, "rebind to a deleted incarnation", c.rebindTo(t, id, c.b), codes.FailedPrecondition)
	if bound := c.boundIdentity(t, id); bound == nil || *bound != c.a {
		t.Errorf("the row names %v", bound)
	}
	c.wantClaims(t, identityclaims.Claim{Identity: c.a, Key: id.String()})
}

func TestAnUnbindReleasesTheClaim(t *testing.T) {
	c := serveClaimed(t, nil)
	id := c.bindClaimed(t, c.a)
	if _, err := c.client.UnbindConnection(as(t, testOperator), &pb.UnbindConnectionRequest{ConnectionId: id.String(), ExpectedVersion: 1}); err != nil {
		t.Fatal(err)
	}
	c.wantClaims(t)
	if err := c.fake.DeleteIdentity(c.a); err != nil {
		t.Errorf("the unbound Identity is still claimed: %v", err)
	}
}

func TestAnUnavailablePolicyServiceRefusesABindButNotOtherWork(t *testing.T) {
	c := serveClaimed(t, nil)
	id := c.bindClaimed(t, c.a)
	c.fake.SetUnavailable(true)
	wantCode(t, "rebind", c.rebindTo(t, id, c.b), codes.Unavailable)
	if bound := c.boundIdentity(t, id); bound == nil || *bound != c.a {
		t.Errorf("the row names %v after a refused rebind", bound)
	}
	if _, err := c.client.UpdateConnection(as(t, testOperator), &pb.UpdateConnectionRequest{
		ConnectionId: id.String(), ExpectedVersion: 1, DisplayName: "test-renamed",
	}); err != nil {
		t.Errorf("a rename while PolicyService is unavailable: %v", err)
	}
	if _, err := c.client.ListConnections(as(t, testOperator), &pb.ListConnectionsRequest{}); err != nil {
		t.Errorf("a listing while PolicyService is unavailable: %v", err)
	}
}

func TestActivatingAConsentClaimsTheConnectionAndAFailedTransactionReleasesIt(t *testing.T) {
	c := serveClaimed(t, nil)
	// A transaction that fails after Activate: the claim does not outlive it.
	failing := c.allowed(t, c.a)
	var activation *Activation
	err := c.store.transaction(t.Context(), func(tx sqlcdb.Tx) error {
		var err error
		if activation, err = c.store.Activate(t.Context(), tx, failing, approver); err != nil {
			return err
		}
		if len(c.fake.Claims()) != 1 {
			t.Errorf("claims = %v inside the transaction, want the new Connection's", c.fake.Claims())
		}
		return errors.New("test: the exchange fails after the bind")
	})
	activation.Finish(t.Context(), err == nil)
	c.wantClaims(t)

	if err := c.activate(t, c.allowed(t, c.a), approver); err != nil {
		t.Fatal(err)
	}
	var connectionID uuid.UUID
	if err := c.db.QueryRowContext(t.Context(), `SELECT id FROM external_connection`).Scan(&connectionID); err != nil {
		t.Fatal(err)
	}
	c.wantClaims(t, identityclaims.Claim{Identity: c.a, Key: connectionID.String()})
}

func TestActivatingAConsentForAnIncarnationThatIsGoneCreatesNoConnection(t *testing.T) {
	c := serveClaimed(t, nil)
	id := c.allowed(t, c.a)
	if err := c.fake.DeleteIdentity(c.a); err != nil {
		t.Fatal(err)
	}
	wantRefusal(t, "activation of a consent for a deleted Identity", c.activate(t, id, approver), refusedCaller)
	var rows int
	if err := c.db.QueryRowContext(t.Context(), `SELECT count(*) FROM external_connection`).Scan(&rows); err != nil || rows != 0 {
		t.Errorf("%d Connections after a refused activation (%v)", rows, err)
	}
}

func TestReconnectingToAnotherIdentityMovesTheClaim(t *testing.T) {
	c := serveClaimed(t, nil)
	id := c.bindClaimed(t, c.a)
	request := reconnect(c.previewed(t), id.String(), 1)
	request.GetAllow().IdentityUid = &c.b.UID
	c.decide(t, request)
	var enrollment uuid.UUID
	if err := c.db.QueryRowContext(t.Context(), `SELECT id FROM connection_enrollment WHERE verdict IS NOT NULL`).Scan(&enrollment); err != nil {
		t.Fatal(err)
	}
	if err := c.activate(t, enrollment, approver); err != nil {
		t.Fatal(err)
	}
	c.wantClaims(t, identityclaims.Claim{Identity: c.b, Key: id.String()})
}

func TestASyncRepairsAStrayAndAMissingClaim(t *testing.T) {
	c := serveClaimed(t, nil)
	// A crash between register and commit left a claim for a Connection that was never written.
	if err := c.fake.Register(t.Context(), c.a, uuid.NewString()); err != nil {
		t.Fatal(err)
	}
	// A crash between commit and register (or a missed release) left a bound Connection without its claim.
	missing := uuid.MustParse(c.active(t, "test-unclaimed", c.b).GetId())
	if err := c.store.SyncClaims(t.Context()); err != nil {
		t.Fatal(err)
	}
	c.wantClaims(t, identityclaims.Claim{Identity: c.b, Key: missing.String()})
}

func TestASyncWhilePolicyServiceIsUnavailableFailsAndChangesNothing(t *testing.T) {
	c := serveClaimed(t, nil)
	id := c.bindClaimed(t, c.a)
	c.fake.SetUnavailable(true)
	if err := c.store.SyncClaims(t.Context()); !errors.Is(err, identityclaims.ErrUnavailable) {
		t.Fatalf("sync = %v, want ErrUnavailable", err)
	}
	c.fake.SetUnavailable(false)
	c.wantClaims(t, identityclaims.Claim{Identity: c.a, Key: id.String()})
}
