package ingress

import (
	"testing"

	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	transport "github.com/agentydragon/ducktape/agentplane/net/peertls"
	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"
	"github.com/agentydragon/ducktape/agentplane/testing/eventually"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// The exporter pushes a Session the Dispatcher recorded as executing as an Identity as a delegating
// actor for it, so History retains that Identity verified live rather than relayed. An Identity
// incarnation that no longer exists is refused.
func TestTheExporterActsForTheIdentityASessionExecutesAs(t *testing.T) {
	fixture := newSamplerExportFixture(t, newSamplerExportPlan(0, 0, false), newSamplerExportPlan(0, 0, false), newSamplerExportPlan(0, 0, false))
	identity := &identitypb.Identity{Name: fixture.identity.Identity.Name, Uid: string(fixture.identity.Identity.UID)}

	delegated := fixture.openSessionExecutingAs(t, identity)
	if err := fixture.source.ChangeModels(t.Context(), delegated, 2, "test-model-delegated"); err != nil {
		t.Fatal(err)
	}
	ctx, _ := samplerExportContext(t)
	if err := samplerExportResult(t, startSamplerExport(ctx, fixture, delegated)); err != nil {
		t.Fatalf("export acting for the Identity: %v", err)
	}
	cursor := assertSamplerHistoryMatchesSource(t, fixture, delegated, "test-model-delegated")
	assertSamplerExportCheckpoint(t, fixture, delegated, &cursor)
	var writerName, identityName, identityUID string
	if err := fixture.historyDB.QueryRowContext(t.Context(), "SELECT writer_service_uri, execution_identity_name, execution_identity_uid FROM session_history WHERE id=$1", delegated).
		Scan(&writerName, &identityName, &identityUID); err != nil {
		t.Fatal(err)
	}
	if writerName != transport.CentralSamplerURI || identityName != identity.Name || identityUID != identity.Uid {
		t.Fatalf("History binding writer=%s identity=%s/%s, want the central sampler acting for %v", writerName, identityName, identityUID, identity)
	}

	fixture.ingress.mu.Lock()
	admissions := append([]auth.Admission(nil), fixture.ingress.admissions...)
	fixture.ingress.mu.Unlock()
	if len(admissions) != 1 {
		t.Fatalf("History admitted %d pushes, want one delegated Session", len(admissions))
	}
	acting, ok := admissions[0].(auth.DelegatedServiceIdentityAdmission)
	if !ok || acting.Actor.SPIFFEID != transport.CentralSamplerURI || acting.EffectiveCaller != (auth.Identity{Name: identity.Name, UID: identity.Uid}) ||
		acting.Provenance.GetSession().GetSessionId() != delegated {
		t.Fatalf("the Identity Session's push was admitted as %#v, want %s acting for %v", admissions[0], transport.CentralSamplerURI, identity)
	}
	if err := fixture.identity.Objects.Delete(t.Context(), fixture.identity.Identity); err != nil {
		t.Fatal(err)
	}
	eventually.Eventually(t, "the Identity view to observe the deletion", func() bool {
		_, found, err := fixture.identities.GetIdentityUID(t.Context(), identity.Name)
		return err == nil && !found
	})
	if err := fixture.source.ChangeModels(t.Context(), delegated, 1, "test-model-after-deletion"); err != nil {
		t.Fatal(err)
	}
	err := samplerExportResult(t, startSamplerExport(ctx, fixture, delegated))
	if status.Code(err) != codes.PermissionDenied {
		t.Fatalf("export for a deleted Identity incarnation = %v, want PermissionDenied", err)
	}
	assertSamplerPending(t, fixture, delegated, true)
}
