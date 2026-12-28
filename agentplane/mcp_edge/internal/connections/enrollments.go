package connections

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"time"

	"github.com/agentydragon/ducktape/agentplane/mcp_edge/internal/sqlcdb"

	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	"github.com/google/uuid"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// An enrollment is the consent of one OAuth authorization in flight. The authorization server creates it and later
// turns an allowed one into a grant; between the two, the operator who previews it first decides it. Only a hash of
// the handle in the consent URL is stored.

// Operator is a person who decides enrollments: the issuer of their token and its subject.
type Operator struct{ Issuer, Subject string }

type verdict string

const (
	verdictAllow verdict = "allow"
	verdictDeny  verdict = "deny"
)

// enrollment is a consent as an operator previews and decides it.
type enrollment struct {
	id uuid.UUID
	// issuer and clientID are the authorization server's and its client's.
	issuer, clientID string
	clientName       *string
	// redirectURI is the OAuth client's; upstreamURL is where an allowed consent sends the browser next.
	redirectURI, upstreamURL string
	expiresAt                time.Time
	version                  int64
	// operator is the first preview's; nil until then.
	operator *Operator
	// verdict is nil until the enrollment is decided, and allowed is nil unless it was allowed.
	verdict *verdict
	allowed *allowance
	// claimedAt is when a code exchange turned the allowed enrollment into a grant; nil until then.
	claimedAt *time.Time
}

// decision is an operator's decision on an enrollment.
type decision struct {
	expectedVersion int64
	// allow is nil for a refusal.
	allow *allowance
}

// allowance is a consent: the exact Identity the Connection acts as, and the Connection.
type allowance struct {
	identity   *auth.Identity
	connection connectionChoice
}

// connectionChoice is the Connection a consent creates or replaces: newConnection or reconnection.
type connectionChoice interface{ choice() }

type newConnection struct{ displayName string }

// reconnection replaces the authority of an existing Connection, as the operator reviewed it at expectedVersion.
type reconnection struct {
	id              uuid.UUID
	expectedVersion int64
}

func (newConnection) choice() {}
func (reconnection) choice()  {}

// decisionResult is the recorded decision: where an allowed one sends the browser next.
type decisionResult struct {
	verdict     verdict
	redirectURL *string
}

var (
	errEnrollmentNotFound = status.Error(codes.NotFound, "enrollment not found")
	errEnrollmentExpired  = status.Error(codes.FailedPrecondition, "enrollment expired; restart authorization")
	errOtherOperator      = status.Error(codes.PermissionDenied, "enrollment is pinned to another operator")
)

func digest(value string) string {
	sum := sha256.Sum256([]byte(value))
	return hex.EncodeToString(sum[:])
}

// lockEnrollment reads the live enrollment the handle names and locks it.
func (s *Store) lockEnrollment(ctx context.Context, tx sqlcdb.Tx, handle string) (enrollment, error) {
	row, rowErr := tx.LockEnrollmentByHandle(ctx, digest(handle))
	e, err := s.enrollmentFromRow(ctx, row, rowErr)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return e, errEnrollmentNotFound
	case err != nil:
		return e, err
	case !e.expiresAt.After(time.Now()):
		return e, errEnrollmentExpired
	}
	return e, nil
}

func (s *Store) enrollmentFromRow(ctx context.Context, r sqlcdb.ConnectionEnrollment, err error) (enrollment, error) {
	if err != nil {
		return enrollment{}, err
	}
	e := enrollment{
		id: r.ID, issuer: r.Issuer, clientID: r.ClientID, clientName: r.ClientName,
		redirectURI: r.RedirectURI, upstreamURL: r.UpstreamURL, expiresAt: r.ExpiresAt, version: r.Version,
		verdict: (*verdict)(r.Verdict), claimedAt: r.ExchangeClaimedAt,
	}
	issuer, subject := r.OperatorIssuer, r.OperatorSubject
	connectionID, connectionVersion, displayName := r.ConnectionID, r.ConnectionVersion, r.DisplayName
	if issuer != nil && subject != nil {
		e.operator = &Operator{Issuer: *issuer, Subject: *subject}
	}
	allowedIdentity, err := identityFromColumns(r.CallerIdentityName, r.CallerIdentityUID)
	if err != nil {
		return e, err
	}
	if allowedIdentity != nil {
		// The row is stored by UID alone; resolve the display name for
		// downstream consumers (claims, grants) that name the identity.
		if name, found, err := s.identityUIDs.GetIdentityName(ctx, allowedIdentity.UID); err == nil && found {
			allowedIdentity.Name = name
		}
		e.allowed = &allowance{identity: allowedIdentity}
		switch {
		case connectionID != nil && connectionVersion != nil:
			e.allowed.connection = reconnection{id: *connectionID, expectedVersion: *connectionVersion}
		case displayName != nil:
			e.allowed.connection = newConnection{displayName: *displayName}
		default:
			return e, fmt.Errorf("%w: enrollment %s allows no Connection", errStored, e.id)
		}
	}
	return e, nil
}

// requireOperator refuses all but the operator of the enrollment's first preview.
func (e enrollment) requireOperator(by Operator) error {
	if e.operator == nil || *e.operator != by {
		return errOtherOperator
	}
	return nil
}

// previewEnrollment shows the operator the enrollment, which the first preview pins to its operator.
func (s *Store) previewEnrollment(ctx context.Context, handle string, by Operator) (enrollment, error) {
	var previewed enrollment
	err := s.transaction(ctx, func(tx sqlcdb.Tx) error {
		e, err := s.lockEnrollment(ctx, tx, handle)
		if err != nil {
			return err
		}
		if e.operator == nil {
			if err := tx.SetOperator(ctx, e.id, &by.Issuer, &by.Subject); err != nil {
				return err
			}
			e.operator = &by
		}
		previewed = e
		return e.requireOperator(by)
	})
	return previewed, err
}

// decideEnrollment records the operator's decision once: any decision after it, even a repeat after a lost answer, is
// refused, and the operator restarts the authorization from the MCP client. An allow records the Identity and the
// Connection: it grants nothing until the authorization server turns it into a grant.
func (s *Store) decideEnrollment(ctx context.Context, handle string, d decision, by Operator) (decisionResult, error) {
	var result decisionResult
	err := s.transaction(ctx, func(tx sqlcdb.Tx) error {
		e, err := s.lockEnrollment(ctx, tx, handle)
		if err != nil {
			return err
		}
		if err := e.requireOperator(by); err != nil {
			return err
		}
		if e.verdict != nil {
			return status.Error(codes.FailedPrecondition, "enrollment already decided; restart authorization")
		}
		if e.version != d.expectedVersion {
			return status.Error(codes.Aborted, "enrollment version changed")
		}
		decided := verdictDeny
		var identityName *string
		var identityUID *uuid.UUID
		var displayName *string
		var connectionID *uuid.UUID
		var connectionVersion *int64
		if d.allow != nil {
			if d.allow.identity == nil {
				return refusedCaller
			}
			selected, live, err := s.selectableIdentity(ctx, *d.allow.identity)
			if err != nil {
				return err
			}
			if !live {
				return status.Error(codes.FailedPrecondition, refusedCaller.Error())
			}
			decided = verdictAllow
			uid, err := parseIdentityUID(selected)
			if err != nil {
				return err
			}
			identityName, identityUID = &selected.Name, &uid
			switch choice := d.allow.connection.(type) {
			case newConnection:
				displayName = &choice.displayName
			case reconnection:
				current, err := tx.ConnectionVersion(ctx, choice.id)
				switch {
				case errors.Is(err, sql.ErrNoRows):
					return errConnectionNotFound
				case err != nil:
					return err
				case current != choice.expectedVersion:
					return status.Error(codes.Aborted, "the Connection changed since it was reviewed; restart authorization")
				}
				connectionID, connectionVersion = &choice.id, &choice.expectedVersion
			}
		}
		if err := tx.DecideEnrollment(ctx, sqlcdb.DecideEnrollmentParams{
			ID: e.id, Verdict: (*string)(&decided), CallerIdentityName: identityName, CallerIdentityUID: identityUID,
			DisplayName: displayName, ConnectionID: connectionID, ConnectionVersion: connectionVersion,
		}); err != nil {
			return err
		}
		result = decisionResult{verdict: decided}
		if decided == verdictAllow {
			result.redirectURL = &e.upstreamURL
		}
		return nil
	})
	return result, err
}
