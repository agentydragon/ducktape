package connections

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"sync"
	"testing"
	"time"

	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"

	"github.com/agentydragon/ducktape/agentplane/action_service/api/contracts/action_servicepb"
	pb "github.com/agentydragon/ducktape/agentplane/mcp_edge/api/connection/connection_servicepb"
	"github.com/agentydragon/ducktape/agentplane/testing/postgres"
	"github.com/google/uuid"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/emptypb"
)

const testUpstreamURL = "https://test-actions.example/authorize/continue"

// sha256Hex is how the authorization server stores a handle.
func sha256Hex(value string) string {
	sum := sha256.Sum256([]byte(value))
	return hex.EncodeToString(sum[:])
}

// enroll stores an enrollment as the authorization server creates one, and returns its handle.
func (s *served) enroll(t *testing.T, expiresAt time.Time) string {
	t.Helper()
	handle := "test-handle-" + uuid.NewString()
	if _, err := s.db.ExecContext(t.Context(), `
		INSERT INTO connection_enrollment (id, handle_hash, issuer, client_id, client_name, redirect_uri, code_challenge,
			upstream_url, expires_at, version)
		VALUES ($1, $2, 'https://test-actions.example', 'test-client', 'Test client',
			'https://test-client.example/callback', $3, $4, $5, 1)`,
		uuid.New(), sha256Hex(handle), "test-challenge-"+uuid.NewString(), testUpstreamURL, expiresAt); err != nil {
		t.Fatal(err)
	}
	return handle
}

func (s *served) preview(t *testing.T, subject, handle string) (*pb.PreviewConnectionEnrollmentResponse, error) {
	t.Helper()
	return s.client.PreviewConnectionEnrollment(as(t, subject), &pb.PreviewConnectionEnrollmentRequest{Handle: handle})
}

// previewed is an enrollment testOperator previewed.
func (s *served) previewed(t *testing.T) string {
	t.Helper()
	handle := s.enroll(t, time.Now().Add(15*time.Minute))
	if _, err := s.preview(t, testOperator, handle); err != nil {
		t.Fatal(err)
	}
	return handle
}

func allowNew(handle string) *pb.DecideConnectionEnrollmentRequest {
	return &pb.DecideConnectionEnrollmentRequest{
		Handle: handle, ExpectedVersion: 1,
		Decision: &pb.DecideConnectionEnrollmentRequest_Allow{Allow: &pb.EnrollmentAllow{
			Identity: &identitypb.Identity{Uid: callerIdentity.UID},
			Connection: &pb.EnrollmentAllow_NewConnection{
				NewConnection: &pb.NewConnection{DisplayName: " test-new-connection "},
			},
		}},
	}
}

func deny(handle string) *pb.DecideConnectionEnrollmentRequest {
	return &pb.DecideConnectionEnrollmentRequest{
		Handle: handle, ExpectedVersion: 1,
		Decision: &pb.DecideConnectionEnrollmentRequest_Deny{Deny: &emptypb.Empty{}},
	}
}

func reconnect(handle, id string, version int64) *pb.DecideConnectionEnrollmentRequest {
	request := allowNew(handle)
	request.GetAllow().Connection = &pb.EnrollmentAllow_Reconnect{Reconnect: &pb.ReconnectConnection{
		ConnectionId: id, ExpectedVersion: version, AuthorityChangeConfirmed: true,
	}}
	return request
}

// storedDecision is the decision an enrollment row records.
type storedDecision struct {
	verdict, displayName, connectionID sql.NullString
	// identityName and identityUID are the exact Identity the operator consented to; NULL when there is none.
	identityName, identityUID sql.NullString
	version                   int64
	connectionVersion         sql.NullInt64
}

func (s *served) storedDecision(t *testing.T, handle string) storedDecision {
	t.Helper()
	var d storedDecision
	if err := s.db.QueryRowContext(
		t.Context(), `
		SELECT verdict, caller_identity_name, caller_identity_uid::text, display_name, connection_id::text, version,
			connection_version
		FROM connection_enrollment WHERE handle_hash = $1`, sha256Hex(handle),
	).Scan(
		&d.verdict, &d.identityName, &d.identityUID, &d.displayName, &d.connectionID, &d.version, &d.connectionVersion,
	); err != nil {
		t.Fatal(err)
	}
	return d
}

func TestTheFirstPreviewPinsAnEnrollmentToItsOperator(t *testing.T) {
	s := serve(t)
	expiresAt := now().Add(15 * time.Minute)
	handle := s.enroll(t, expiresAt)
	got, err := s.preview(t, testOperator, handle)
	if err != nil {
		t.Fatal(err)
	}
	if got.GetClientId() != "test-client" || got.GetClientName() != "Test client" ||
		got.GetRedirectUri() != "https://test-client.example/callback" || !got.GetExpiresAt().AsTime().Equal(expiresAt) ||
		got.GetVersion() != 1 {
		t.Errorf("preview %v", got)
	}
	// The authorization server reads the operator back as these columns.
	var issuer, subject string
	if err := s.db.QueryRowContext(t.Context(), `
		SELECT operator_issuer, operator_subject FROM connection_enrollment WHERE handle_hash = $1`,
		sha256Hex(handle)).Scan(&issuer, &subject); err != nil {
		t.Fatal(err)
	}
	if issuer != testIssuer || subject != testOperator {
		t.Errorf("pinned to %s, %s", issuer, subject)
	}
	if _, err := s.preview(t, testOperator, handle); err != nil {
		t.Errorf("a second preview by the pinned operator: %v", err)
	}
	_, err = s.preview(t, testOtherOperator, handle)
	wantCode(t, "a preview by another operator", err, codes.PermissionDenied)
	_, err = s.client.DecideConnectionEnrollment(as(t, testOtherOperator), deny(handle))
	wantCode(t, "a decision by another operator", err, codes.PermissionDenied)

	// Only a preview pins an enrollment: a decision on one nobody previewed is refused.
	_, err = s.client.DecideConnectionEnrollment(as(t, testOperator), deny(s.enroll(t, expiresAt)))
	wantCode(t, "a decision before any preview", err, codes.PermissionDenied)
}

func TestAPreviewRefusesAnUnknownOrExpiredEnrollment(t *testing.T) {
	s := serve(t)
	_, err := s.preview(t, testOperator, "test-unknown-handle")
	wantCode(t, "an unknown handle", err, codes.NotFound)
	_, err = s.preview(t, testOperator, s.enroll(t, time.Now().Add(-time.Second)))
	wantCode(t, "an expired enrollment", err, codes.FailedPrecondition)
}

func TestAnAllowIsRecordedOnceAndEveryDecisionAfterItIsRefused(t *testing.T) {
	s := serve(t)
	handle := s.previewed(t)
	const decisions = 4
	answers := make([]*pb.DecideConnectionEnrollmentResponse, decisions)
	failures := make([]error, decisions)
	var wg sync.WaitGroup
	for i := range decisions {
		wg.Go(func() {
			answers[i], failures[i] = s.client.DecideConnectionEnrollment(as(t, testOperator), allowNew(handle))
		})
	}
	wg.Wait()
	// One of the same decision, made at once, is recorded; the others are decisions after it.
	recorded := 0
	for i, answer := range answers {
		switch {
		case failures[i] == nil && answer.GetVerdict() == action_servicepb.Verdict_VERDICT_ALLOW &&
			answer.GetRedirectUrl() == testUpstreamURL:
			recorded++
		case status.Code(failures[i]) != codes.FailedPrecondition:
			t.Errorf("decision %d: %v, %v", i, answer, failures[i])
		}
	}
	if recorded != 1 {
		t.Errorf("%d decisions recorded", recorded)
	}
	got := s.storedDecision(t, handle)
	if got.verdict.String != "allow" || got.identityName.String != callerIdentity.Name ||
		got.identityUID.String != callerIdentity.UID ||
		got.displayName.String != "test-new-connection" || got.connectionID.Valid || got.version != 2 {
		t.Errorf("recorded %+v", got)
	}
	// An allow creates no Connection: the authorization server does, once the client exchanges its code.
	connections := postgres.Count(t, s.db, `SELECT count(*) FROM external_connection`)
	if connections != 0 {
		t.Errorf("%d Connections after an allow", connections)
	}

	_, err := s.client.DecideConnectionEnrollment(as(t, testOperator), deny(handle))
	wantCode(t, "a deny after the allow", err, codes.FailedPrecondition)
}

func TestADenyRecordsNoIdentityAndSendsTheBrowserNowhere(t *testing.T) {
	s := serve(t)
	handle := s.previewed(t)
	answer, err := s.client.DecideConnectionEnrollment(as(t, testOperator), deny(handle))
	if err != nil {
		t.Fatal(err)
	}
	if answer.GetVerdict() != action_servicepb.Verdict_VERDICT_DENY || answer.RedirectUrl != nil {
		t.Errorf("answer %v", answer)
	}
	if got := s.storedDecision(t, handle); got.verdict.String != "deny" || got.identityName.Valid || got.version != 2 {
		t.Errorf("recorded %+v", got)
	}
}

func TestADecisionNeedsTheReviewedVersionAndALiveIdentity(t *testing.T) {
	s := serve(t)
	handle := s.previewed(t)
	stale := deny(handle)
	stale.ExpectedVersion = 2
	_, err := s.client.DecideConnectionEnrollment(as(t, testOperator), stale)
	wantCode(t, "a decision at a stale version", err, codes.Aborted)
	unlabeled := allowNew(handle)
	unlabeled.GetAllow().Identity = identityMessage(unavailableIdentity)
	_, err = s.client.DecideConnectionEnrollment(as(t, testOperator), unlabeled)
	wantCode(t, "an allow of a non-live Identity", err, codes.FailedPrecondition)
	s.identities.goStale()
	_, err = s.client.DecideConnectionEnrollment(as(t, testOperator), allowNew(handle))
	wantCode(t, "an allow while the view of Identities is stale", err, codes.FailedPrecondition)
	// None of them was recorded.
	if got := s.storedDecision(t, handle); got.verdict.Valid || got.version != 1 {
		t.Errorf("recorded %+v", got)
	}
}

func TestAMalformedDecisionIsAnInvalidArgument(t *testing.T) {
	s := serve(t)
	handle := s.previewed(t)
	for name, change := range map[string]func(*pb.DecideConnectionEnrollmentRequest){
		"no decision":               func(r *pb.DecideConnectionEnrollmentRequest) { r.Decision = nil },
		"version 0":                 func(r *pb.DecideConnectionEnrollmentRequest) { r.ExpectedVersion = 0 },
		"an allow of no Identity":   func(r *pb.DecideConnectionEnrollmentRequest) { r.GetAllow().Identity = nil },
		"an allow of no Connection": func(r *pb.DecideConnectionEnrollmentRequest) { r.GetAllow().Connection = nil },
		"a blank Connection name": func(r *pb.DecideConnectionEnrollmentRequest) {
			r.GetAllow().GetNewConnection().DisplayName = " "
		},
		"an unconfirmed reconnect": func(r *pb.DecideConnectionEnrollmentRequest) {
			r.GetAllow().Connection = &pb.EnrollmentAllow_Reconnect{Reconnect: &pb.ReconnectConnection{
				ConnectionId: uuid.NewString(), ExpectedVersion: 1,
			}}
		},
		"a reconnect of a malformed id": func(r *pb.DecideConnectionEnrollmentRequest) {
			r.GetAllow().Connection = &pb.EnrollmentAllow_Reconnect{Reconnect: &pb.ReconnectConnection{
				ConnectionId: "test-not-a-uuid", ExpectedVersion: 1, AuthorityChangeConfirmed: true,
			}}
		},
	} {
		request := allowNew(handle)
		change(request)
		_, err := s.client.DecideConnectionEnrollment(as(t, testOperator), request)
		wantCode(t, name, err, codes.InvalidArgument)
	}
}

func TestAReconnectRecordsTheConnectionAtTheVersionReviewed(t *testing.T) {
	s := serve(t)
	c := s.active(t, "test-reconnected", callerIdentity)
	handle := s.previewed(t)
	answer, err := s.client.DecideConnectionEnrollment(as(t, testOperator), reconnect(handle, c.GetId(), 1))
	if err != nil || answer.GetVerdict() != action_servicepb.Verdict_VERDICT_ALLOW {
		t.Fatalf("reconnect: %v, %v", answer, err)
	}
	if got := s.storedDecision(t, handle); got.connectionID.String != c.GetId() || got.connectionVersion.Int64 != 1 ||
		got.displayName.Valid {
		t.Errorf("recorded %+v", got)
	}

	if _, err := s.client.UpdateConnection(as(t, testOperator), &pb.UpdateConnectionRequest{
		ConnectionId: c.GetId(), ExpectedVersion: 1, DisplayName: "test-changed",
	}); err != nil {
		t.Fatal(err)
	}
	_, err = s.client.DecideConnectionEnrollment(as(t, testOperator), reconnect(s.previewed(t), c.GetId(), 1))
	wantCode(t, "a reconnect of a Connection changed since review", err, codes.Aborted)
	_, err = s.client.DecideConnectionEnrollment(as(t, testOperator), reconnect(s.previewed(t), uuid.NewString(), 1))
	wantCode(t, "a reconnect of an unknown Connection", err, codes.NotFound)
}
