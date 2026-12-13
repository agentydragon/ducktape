// Package threads stores App-owned Thread metadata, drafts and notice acknowledgements.
package threads

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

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
		var inserted uuid.UUID
		err := tx.QueryRowContext(ctx, `
			INSERT INTO thread (id, created_at)
			VALUES ($1, $2)
			ON CONFLICT (id) DO NOTHING
			RETURNING id
		`, id, s.now().UTC()).Scan(&inserted)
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
	thread, err := scanThread(s.db.QueryRowContext(ctx, `
		SELECT id, created_at, name
		  FROM thread WHERE id = $1
	`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &thread, nil
}

// ListPage returns newest-first App metadata using the cursor.
func (s *Store) ListPage(ctx context.Context, limit int, after *PageCursor) (Page, error) {
	if limit < 1 || limit > MaxPage {
		return Page{}, fmt.Errorf("thread page size must be between 1 and %d: %d", MaxPage, limit)
	}
	query := `
		SELECT id, created_at, name
		  FROM thread
		 ORDER BY created_at DESC, id DESC
		 LIMIT $1
	`
	args := []any{limit + 1}
	if after != nil {
		query = `
			SELECT id, created_at, name
			  FROM thread
			 WHERE (created_at, id) < ($1, $2)
			 ORDER BY created_at DESC, id DESC
			 LIMIT $3
		`
		args = []any{after.CreatedAt, after.ID, limit + 1}
	}
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return Page{}, err
	}
	defer rows.Close()
	page := Page{Threads: make([]Thread, 0, limit)}
	for rows.Next() {
		thread, err := scanThread(rows)
		if err != nil {
			return Page{}, err
		}
		if len(page.Threads) == limit {
			last := page.Threads[len(page.Threads)-1]
			page.Next = &PageCursor{CreatedAt: last.CreatedAt, ID: last.ID}
			break
		}
		page.Threads = append(page.Threads, thread)
	}
	if err := rows.Err(); err != nil {
		return Page{}, err
	}
	return page, nil
}

// Rename sets or clears an operator-controlled title.
func (s *Store) Rename(ctx context.Context, id uuid.UUID, name *string) (Thread, error) {
	var thread Thread
	err := postgres.Transaction(ctx, s.db, sql.TxOptions{}, func(tx *sql.Tx) error {
		var err error
		thread, err = scanThread(tx.QueryRowContext(ctx, `
			INSERT INTO thread (id, created_at, name)
			VALUES ($1, $3, $2)
			ON CONFLICT (id) DO UPDATE SET name = EXCLUDED.name
			RETURNING id, created_at, name
		`, id, name, s.now().UTC()))
		if err != nil {
			return err
		}
		return postgres.Notify(ctx, tx, UpdatesChannel, "")
	})
	return thread, err
}

func scanThread(scanner interface{ Scan(...any) error }) (Thread, error) {
	var thread Thread
	var name sql.NullString
	err := scanner.Scan(
		&thread.ID,
		&thread.CreatedAt,
		&name,
	)
	if err != nil {
		return Thread{}, err
	}
	if name.Valid {
		thread.Name = &name.String
	}
	return thread, nil
}
