// Package subscriptionstore holds the GitHub Observer's subscriptions and their source scheduling in its PostgreSQL
// database. The mailboxes they feed belong to the Session Dispatcher.
//
// Every write is one short transaction, and a write that changes what a worker follows commits a NOTIFY on
// wakeup.WorkChannel. A notification carries nothing: the rows stay the authority.
package subscriptionstore

import (
	"database/sql"

	"github.com/agentydragon/ducktape/agentplane/github_observer/internal/transaction"
	"go.opentelemetry.io/otel/metric"
)

// Store reads and writes the GitHub Observer's database.
type Store struct {
	db     *sql.DB
	runner *transaction.Runner

	mailboxRetries metric.Int64Counter
}

func New(db *sql.DB, runner *transaction.Runner) *Store {
	return &Store{db: db, runner: runner}
}
