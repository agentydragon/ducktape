// Package fanout matches committed GitHub facts and publishes them to Session mailboxes.
package fanout

import (
	"database/sql"
	"time"

	"github.com/agentydragon/ducktape/agentplane/github_observer/internal/mailbox"
	"github.com/agentydragon/ducktape/agentplane/github_observer/internal/subscriptionstore"
	"github.com/agentydragon/ducktape/agentplane/github_observer/internal/transaction"
)

type Coordinator struct {
	db            *sql.DB
	runner        *transaction.Runner
	subscriptions *subscriptionstore.Store
	// mailbox receives the events the Session Dispatcher stores for each Session.
	mailbox          mailbox.Appender
	redeliveryWindow time.Duration
	receiptMetrics   *receiptMetrics
	passMetrics      *passMetrics
}

func New(db *sql.DB, runner *transaction.Runner, subscriptions *subscriptionstore.Store, mailbox mailbox.Appender, redeliveryWindow time.Duration) *Coordinator {
	return &Coordinator{db: db, runner: runner, subscriptions: subscriptions, mailbox: mailbox, redeliveryWindow: redeliveryWindow}
}

func now() time.Time { return time.Now().UTC().Truncate(time.Microsecond) }
