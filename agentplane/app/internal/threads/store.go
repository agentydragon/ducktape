// Package threads stores App-owned Thread metadata, drafts and notice acknowledgements.
package threads

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/agentydragon/ducktape/agentplane/app/internal/sqlcdb"

	"github.com/agentydragon/ducktape/agentplane/postgres"
	"github.com/google/uuid"
)

const (
	UpdatesChannel = "agentplane_thread_updates"
	MaxPage        = 200
)

// Operator identifies the same OIDC account across browser logins and App replicas.
type Operator struct {
	Issuer  string
	Subject string
}

// OperatorScope confines drafts and notice acknowledgements to one account and Session.
type OperatorScope struct {
	Operator
	ThreadID uuid.UUID
}

// Thread is App-owned metadata for one Session.
type Thread struct {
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
	Threads []Thread
	Next    *PageCursor
}

// Store persists app-owned thread metadata in PostgreSQL.
type Store struct {
	db  *sql.DB
	now func() time.Time
}

// NewStore creates a thread metadata store.
func NewStore(db *sql.DB) *Store { return &Store{db: db, now: time.Now} }

// OpenThread creates metadata for a Session opened through the App.
// Reopening the same ID leaves the existing row unchanged.
func (s *Store) OpenThread(ctx context.Context, id uuid.UUID) error {
	return postgres.Transaction(ctx, s.db, sql.TxOptions{}, func(tx *sql.Tx) error {
		_, err := sqlcdb.New(tx).OpenThread(ctx, sqlcdb.OpenThreadParams{
			ID:        id,
			CreatedAt: s.now().UTC(),
		})
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		return postgres.Notify(ctx, tx, UpdatesChannel, "")
	})
}

// GetThread returns the metadata row, or nil when the App has no metadata for this Session.
func (s *Store) GetThread(ctx context.Context, id uuid.UUID) (*Thread, error) {
	thread, err := sqlcdb.New(s.db).GetThread(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	result := Thread(thread)
	return &result, nil
}

// ListPage returns newest-first App metadata using the cursor.
func (s *Store) ListPage(ctx context.Context, limit int, after *PageCursor) (Page, error) {
	if limit < 1 || limit > MaxPage {
		return Page{}, fmt.Errorf("thread page size must be between 1 and %d: %d", MaxPage, limit)
	}
	params := sqlcdb.ListThreadsParams{LimitCount: int32(limit + 1)}
	if after != nil {
		params.CursorAt, params.CursorID, params.HasCursor = after.CreatedAt, after.ID, true
	}
	rows, err := sqlcdb.New(s.db).ListThreads(ctx, params)
	if err != nil {
		return Page{}, err
	}

	page := Page{Threads: make([]Thread, 0, limit)}
	for _, row := range rows {
		thread := Thread(row)
		if len(page.Threads) == limit {
			last := page.Threads[len(page.Threads)-1]
			page.Next = &PageCursor{CreatedAt: last.CreatedAt, ID: last.ID}
			break
		}
		page.Threads = append(page.Threads, thread)
	}
	return page, nil
}

// Rename sets or clears an operator-controlled title.
func (s *Store) Rename(ctx context.Context, id uuid.UUID, name *string) (Thread, error) {
	var thread Thread
	err := postgres.Transaction(ctx, s.db, sql.TxOptions{}, func(tx *sql.Tx) error {
		row, err := sqlcdb.New(tx).RenameThread(ctx, sqlcdb.RenameThreadParams{
			ID:        id,
			Name:      name,
			CreatedAt: s.now().UTC(),
		})
		thread = Thread(row)
		if err != nil {
			return err
		}
		return postgres.Notify(ctx, tx, UpdatesChannel, "")
	})
	return thread, err
}
