package session

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"time"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	pendingloginpb "github.com/agentydragon/ducktape/agentplane/app/internal/auth/session/pendinglogin"
	"github.com/agentydragon/ducktape/agentplane/app/internal/sqlcdb"

	"github.com/agentydragon/ducktape/agentplane/postgres"
)

const SessionUpdatesChannel = "agentplane_operator_sessions"

// ID is the one-way database key for a signed browser-session handle.
type ID string

// Attempt is the app-owned state for one authorization-code flow, persisted with the session as a
// pendingloginpb.PendingLogin.
type Attempt struct {
	Nonce        string
	CodeVerifier string
	ExpiresAt    time.Time
}

// Tokens are the provider tokens persisted for a logged-in browser session.
type Tokens struct {
	AccessToken  string
	ExpiresAt    time.Time
	RefreshToken string
}

// Login is the authenticated operator and its provider tokens persisted in a browser session.
type Login struct {
	Issuer   string
	Subject  string
	Username string
	Tokens   *Tokens
}

// Record is the persisted browser-session snapshot returned by an expiry-aware read.
type Record struct {
	ID                ID
	ExpiresAt         time.Time
	AbsoluteExpiresAt time.Time
	PendingLogins     map[string]Attempt
	Login             *Login
}

// Store owns browser-session rows and their SQL transactions.
type Store struct {
	db   *sql.DB
	idle time.Duration
	step time.Duration
	now  func() time.Time
}

// NewStore creates a store with the configured idle lifetime and activity update step.
func NewStore(db *sql.DB, idle, step time.Duration) *Store {
	return &Store{db: db, idle: idle, step: step, now: time.Now}
}

// IDForHandle derives the database key from a verified opaque browser-session handle.
func IDForHandle(handle string) ID {
	sum := sha256.Sum256([]byte(handle))
	return ID(hex.EncodeToString(sum[:]))
}

func newHandle() (string, error) {
	bytes := make([]byte, 32)
	if _, err := rand.Read(bytes); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(bytes), nil
}

// Read returns the current row and advances its idle deadline when the activity step is due.
func (s *Store) Read(ctx context.Context, id ID) (*Record, error) {
	row, err := decodeSession(sqlcdb.New(s.db).GetSession(ctx, string(id)))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	now := s.now().UTC()
	if !row.ExpiresAt.After(now) {
		tx, beginErr := s.db.BeginTx(ctx, nil)
		if beginErr != nil {
			return nil, beginErr
		}
		defer tx.Rollback()

		_, err = sqlcdb.New(tx).DeleteExpired(ctx, string(id), now)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return nil, err
		}
		if err == nil {
			if err := postgres.Notify(ctx, tx, SessionUpdatesChannel, ""); err != nil {
				return nil, err
			}
		}
		if err := tx.Commit(); err != nil {
			return nil, err
		}
		return nil, nil
	}
	deadline := now.Add(s.idle)
	if deadline.After(row.AbsoluteExpiresAt) {
		deadline = row.AbsoluteExpiresAt
	}
	step := s.step
	if half := s.idle / 2; half < step {
		step = half
	}
	if deadline.Sub(row.ExpiresAt) > step {

		count, err := sqlcdb.New(s.db).ExtendSession(ctx, string(id), deadline)
		if err != nil {
			return nil, err
		}
		if count > 0 {
			row.ExpiresAt = deadline
		}
	}
	return row, nil
}

func decodeSession(saved sqlcdb.GetSessionRow, err error) (*Record, error) {
	if err != nil {
		return nil, err
	}
	row := Record{ID: ID(saved.ID), ExpiresAt: saved.ExpiresAt, AbsoluteExpiresAt: saved.AbsoluteExpiresAt}
	var pending pendingloginpb.PendingLogins
	if err := proto.Unmarshal(saved.PendingLogins, &pending); err != nil {
		return nil, fmt.Errorf("decode pending logins of browser session: %w", err)
	}
	row.PendingLogins = make(map[string]Attempt, len(pending.GetByState()))
	for state, attempt := range pending.GetByState() {
		row.PendingLogins[state] = Attempt{Nonce: attempt.GetNonce(), CodeVerifier: attempt.GetCodeVerifier(), ExpiresAt: attempt.GetExpiresAt().AsTime()}
	}
	if saved.OperatorIssuer != nil {
		row.Login = &Login{Issuer: *saved.OperatorIssuer}
		if saved.OperatorSubject != nil {
			row.Login.Subject = *saved.OperatorSubject
		}
		if saved.OperatorUsername != nil {
			row.Login.Username = *saved.OperatorUsername
		}
		if saved.AccessToken != nil {
			row.Login.Tokens = &Tokens{AccessToken: *saved.AccessToken}
			if saved.AccessTokenExpiresAt != nil {
				row.Login.Tokens.ExpiresAt = *saved.AccessTokenExpiresAt
			}
			if saved.RefreshToken != nil {
				row.Login.Tokens.RefreshToken = *saved.RefreshToken
			}
		}
	}
	return &row, nil
}

func encodePendingLogins(attempts map[string]Attempt) ([]byte, error) {
	pending := &pendingloginpb.PendingLogins{ByState: make(map[string]*pendingloginpb.PendingLogin, len(attempts))}
	for state, attempt := range attempts {
		pending.ByState[state] = &pendingloginpb.PendingLogin{
			Nonce: attempt.Nonce, CodeVerifier: attempt.CodeVerifier, ExpiresAt: timestamppb.New(attempt.ExpiresAt),
		}
	}
	return proto.Marshal(pending)
}

// Create inserts a pending browser session and returns its opaque cookie handle.
func (s *Store) Create(ctx context.Context, payload map[string]Attempt, absolute time.Time) (string, error) {
	handle, err := newHandle()
	if err != nil {
		return "", err
	}
	pending, err := encodePendingLogins(payload)
	if err != nil {
		return "", err
	}
	deadline := s.now().UTC().Add(s.idle)
	if deadline.After(absolute) {
		deadline = absolute
	}
	err = sqlcdb.New(s.db).InsertPending(ctx, sqlcdb.InsertPendingParams{
		ID:                string(IDForHandle(handle)),
		ExpiresAt:         deadline,
		AbsoluteExpiresAt: absolute,
		PendingLogins:     pending,
	})
	if err != nil {
		return "", err
	}
	return handle, nil
}

// CompleteLogin atomically consumes a pending row and inserts its authenticated replacement.
func (s *Store) CompleteLogin(ctx context.Context, pendingID ID, payload map[string]Attempt, login Login, absolute time.Time) (string, bool, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return "", false, err
	}
	defer tx.Rollback()
	if pendingID != "" {
		count, err := sqlcdb.New(tx).DeleteSession(ctx, string(pendingID))
		if err != nil {
			return "", false, err
		}

		if count == 0 {
			return "", false, nil
		}
	}
	handle, err := newHandle()
	if err != nil {
		return "", false, err
	}
	pending, err := encodePendingLogins(payload)
	if err != nil {
		return "", false, err
	}
	deadline := s.now().UTC().Add(s.idle)
	if deadline.After(absolute) {
		deadline = absolute
	}
	var accessToken, refreshToken *string
	var tokenExpiry *time.Time
	if login.Tokens != nil {
		accessToken, tokenExpiry = &login.Tokens.AccessToken, &login.Tokens.ExpiresAt
		if login.Tokens.RefreshToken != "" {
			refreshToken = &login.Tokens.RefreshToken
		}
	}
	err = sqlcdb.New(tx).InsertSession(ctx, sqlcdb.InsertSessionParams{
		ID:                   string(IDForHandle(handle)),
		ExpiresAt:            deadline,
		AbsoluteExpiresAt:    absolute,
		PendingLogins:        pending,
		OperatorIssuer:       &login.Issuer,
		OperatorSubject:      &login.Subject,
		OperatorUsername:     &login.Username,
		AccessToken:          accessToken,
		AccessTokenExpiresAt: tokenExpiry,
		RefreshToken:         refreshToken,
	})
	if err != nil {
		return "", false, err
	}
	err = sqlcdb.New(tx).PruneSessions(ctx, s.now().UTC())
	if err != nil {
		return "", false, err
	}
	if err := postgres.Notify(ctx, tx, SessionUpdatesChannel, ""); err != nil {
		return "", false, err
	}
	if err := tx.Commit(); err != nil {
		return "", false, err
	}
	return handle, true, nil
}

// SavePending merges request-local changes into the current row without resurrecting deleted rows.
func (s *Store) SavePending(ctx context.Context, id ID, before, after map[string]Attempt) (bool, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	saved, err := sqlcdb.New(tx).LockSession(ctx, string(id))
	row, err := decodeSession(sqlcdb.GetSessionRow(saved), err)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if !row.ExpiresAt.After(s.now().UTC()) {
		if err := deleteAndNotify(ctx, tx, string(id)); err != nil {
			return false, err
		}
		if err := tx.Commit(); err != nil {
			return false, err
		}
		return false, nil
	}
	merged := mergeLoginAttempts(row.PendingLogins, before, after)
	if row.Login == nil && len(merged) == 0 {
		if err := deleteAndNotify(ctx, tx, string(id)); err != nil {
			return false, err
		}
		if err := tx.Commit(); err != nil {
			return false, err
		}
		return false, nil
	}
	pending, err := encodePendingLogins(merged)
	if err != nil {
		return false, err
	}
	if err := sqlcdb.New(tx).SetPendingLogins(ctx, string(id), pending); err != nil {
		return false, err
	}
	if err := tx.Commit(); err != nil {
		return false, err
	}
	return true, nil
}

func mergeLoginAttempts(current, before, after map[string]Attempt) map[string]Attempt {
	merged := make(map[string]Attempt, len(current)+len(after))
	for key, value := range current {
		_, inBefore := before[key]
		_, inAfter := after[key]
		if !inAfter && inBefore {
			continue
		}
		merged[key] = value
	}
	for key, value := range after {
		old, existed := before[key]
		if !existed || old != value {
			merged[key] = value
		}
	}
	return merged
}

// Terminate deletes the row and notifies watchers in the same transaction.
func (s *Store) Terminate(ctx context.Context, id ID) error {
	return postgres.Transaction(ctx, s.db, sql.TxOptions{}, func(tx *sql.Tx) error {
		return deleteAndNotify(ctx, tx, string(id))
	})
}

func deleteAndNotify(ctx context.Context, tx *sql.Tx, id string) error {
	count, err := sqlcdb.New(tx).DeleteSession(ctx, string(id))
	if err != nil {
		return err
	}

	if err != nil || count == 0 {
		return err
	}
	return postgres.Notify(ctx, tx, SessionUpdatesChannel, "")
}

// UntilTerminated returns when a row is deleted or expires, observing database notifications.
func (s *Store) UntilTerminated(ctx context.Context, id ID, changes ChangeSource) error {
	var signal <-chan struct{}
	var unsubscribe func()
	if changes != nil {
		var err error
		signal, unsubscribe, err = changes.Subscribe(SessionUpdatesChannel)
		if err != nil {
			return err
		}
		defer unsubscribe()
	}
	for {
		expiry, err := sqlcdb.New(s.db).SessionExpiry(ctx, string(id))
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		remaining := expiry.Sub(s.now().UTC())
		if remaining <= 0 {
			return nil
		}
		timer := time.NewTimer(remaining)
		if signal == nil {
			select {
			case <-ctx.Done():
				timer.Stop()
				return ctx.Err()
			case <-timer.C:
				return nil
			}
		}
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-signal:
			if !timer.Stop() {
				<-timer.C
			}
		case <-timer.C:
			return nil
		}
	}
}

type ChangeSource interface {
	Subscribe(channels ...string) (<-chan struct{}, func(), error)
}

// RefreshLogin serializes refresh-token use with termination for this row. The update callback
// runs while the row transaction is held; it must not recursively access this row. Returning nil
// deletes and notifies instead of replacing the login. A missing or expired row never calls update.
func (s *Store) RefreshLogin(ctx context.Context, id ID, update func(*Login) (*Login, error)) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	saved, err := sqlcdb.New(tx).LockSession(ctx, string(id))
	row, err := decodeSession(sqlcdb.GetSessionRow(saved), err)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if !row.ExpiresAt.After(s.now().UTC()) {
		if err := deleteAndNotify(ctx, tx, string(id)); err != nil {
			return err
		}
		return tx.Commit()
	}
	if row.Login == nil {
		return tx.Commit()
	}
	updated, err := update(row.Login)
	if err != nil {
		return err
	}
	if updated == nil {
		if err := deleteAndNotify(ctx, tx, string(id)); err != nil {
			return err
		}
		return tx.Commit()
	}
	var access, refresh *string
	var expiry *time.Time
	if updated.Tokens != nil {
		access, expiry = &updated.Tokens.AccessToken, &updated.Tokens.ExpiresAt
		if updated.Tokens.RefreshToken != "" {
			refresh = &updated.Tokens.RefreshToken
		}
	}
	err = sqlcdb.New(tx).RotateSession(ctx, sqlcdb.RotateSessionParams{
		ID:                   string(id),
		OperatorIssuer:       &updated.Issuer,
		OperatorSubject:      &updated.Subject,
		OperatorUsername:     &updated.Username,
		AccessToken:          access,
		AccessTokenExpiresAt: expiry,
		RefreshToken:         refresh,
	})
	if err != nil {
		return err
	}
	return tx.Commit()
}
