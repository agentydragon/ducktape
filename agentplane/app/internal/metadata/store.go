// Package metadata stores App-owned Session metadata and notice acknowledgements.
package metadata

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/agentydragon/ducktape/agentplane/app/internal/preferences"
	"github.com/agentydragon/ducktape/agentplane/app/internal/sqlcdb"
	"github.com/agentydragon/ducktape/agentplane/postgres"
	"github.com/google/uuid"
)

const (
	SessionMetadataChannel = "agentplane_session_metadata"
	// Keep readers here until all writers publish both channels. Switch readers in the
	// next rollout, then remove this notification once all legacy listeners have drained.
	LegacyMetadataChannel = "agentplane_thread_updates"
	MaxPage               = 200
)

// SessionScope identifies the operator acknowledging notices for a Session.
type SessionScope struct {
	preferences.Operator
	SessionID uuid.UUID
}

// OperatorScope identifies private state for an authored Thread.
type OperatorScope struct {
	preferences.Operator
	ThreadID uuid.UUID
}

// SessionMetadata is App-owned metadata for one Session.
type SessionMetadata struct {
	ID        uuid.UUID
	CreatedAt time.Time
	Name      *string
}

// PageCursor is the final row of a metadata page, in newest-first listing order.
type PageCursor struct {
	CreatedAt time.Time
	ID        uuid.UUID
}

// Page contains App-owned metadata and a cursor when another page may exist.
type Page struct {
	Sessions []SessionMetadata
	Next     *PageCursor
}

// Store persists app-owned Session metadata in PostgreSQL.
type Store struct {
	db  *sql.DB
	now func() time.Time
}

// NewStore creates a Session metadata store.
func NewStore(db *sql.DB) *Store { return &Store{db: db, now: time.Now} }

func notifySessionMetadata(ctx context.Context, tx *sql.Tx) error {
	if err := postgres.Notify(ctx, tx, SessionMetadataChannel, ""); err != nil {
		return err
	}
	return postgres.Notify(ctx, tx, LegacyMetadataChannel, "")
}

// OpenSessionMetadata creates metadata for a Session opened through the App.
// Reopening the same ID leaves the existing row unchanged.
func (s *Store) OpenSessionMetadata(ctx context.Context, id uuid.UUID) error {
	return postgres.Transaction(ctx, s.db, sql.TxOptions{}, func(tx *sql.Tx) error {
		_, err := sqlcdb.New(tx).OpenSessionMetadata(ctx, id, s.now().UTC())
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		return notifySessionMetadata(ctx, tx)
	})
}

// GetSessionMetadata returns the metadata row, or nil when the App has no metadata for this Session.
func (s *Store) GetSessionMetadata(ctx context.Context, id uuid.UUID) (*SessionMetadata, error) {
	row, err := sqlcdb.New(s.db).GetSessionMetadata(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	result := SessionMetadata(row)
	return &result, nil
}

// ListPage returns newest-first App metadata using the cursor.
func (s *Store) ListPage(ctx context.Context, limit int, after *PageCursor) (Page, error) {
	if limit < 1 || limit > MaxPage {
		return Page{}, fmt.Errorf("Session metadata page size must be between 1 and %d: %d", MaxPage, limit)
	}
	params := sqlcdb.ListSessionMetadataParams{LimitCount: int32(limit + 1)}
	if after != nil {
		params.CursorAt, params.CursorID, params.HasCursor = after.CreatedAt, after.ID, true
	}
	rows, err := sqlcdb.New(s.db).ListSessionMetadata(ctx, params)
	if err != nil {
		return Page{}, err
	}

	page := Page{Sessions: make([]SessionMetadata, 0, limit)}
	for _, row := range rows {
		metadata := SessionMetadata(row)
		if len(page.Sessions) == limit {
			last := page.Sessions[len(page.Sessions)-1]
			page.Next = &PageCursor{CreatedAt: last.CreatedAt, ID: last.ID}
			break
		}
		page.Sessions = append(page.Sessions, metadata)
	}
	return page, nil
}

// Rename sets or clears an operator-controlled title.
func (s *Store) Rename(ctx context.Context, id uuid.UUID, name *string) (SessionMetadata, error) {
	var result SessionMetadata
	err := postgres.Transaction(ctx, s.db, sql.TxOptions{}, func(tx *sql.Tx) error {
		row, err := sqlcdb.New(tx).RenameSession(ctx, id, name, s.now().UTC())
		result = SessionMetadata(row)
		if err != nil {
			return err
		}
		return notifySessionMetadata(ctx, tx)
	})
	return result, err
}
