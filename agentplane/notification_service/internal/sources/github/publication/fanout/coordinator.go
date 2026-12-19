// Package fanout matches committed GitHub facts and publishes them to Session mailboxes.
package fanout

import (
	"database/sql"
	"time"

	"github.com/agentydragon/ducktape/agentplane/notification_service/internal/sources/github/publication"

	"github.com/agentydragon/ducktape/agentplane/notification_service/internal/mailbox"
	"github.com/agentydragon/ducktape/agentplane/notification_service/internal/subscriptionstore"
	"github.com/agentydragon/ducktape/agentplane/notification_service/internal/transaction"
)

type Coordinator struct {
	db            *sql.DB
	runner        *transaction.Runner
	subscriptions *subscriptionstore.Store
	// mailbox receives the events the Session Dispatcher stores for each Session.
	mailbox        mailbox.Appender
	publication    publication.Adapter
	receiptMetrics *receiptMetrics
	passMetrics    *passMetrics
}

func New(db *sql.DB, runner *transaction.Runner, subscriptions *subscriptionstore.Store, mailbox mailbox.Appender, publisher publication.Adapter) *Coordinator {
	return &Coordinator{db: db, runner: runner, subscriptions: subscriptions, mailbox: mailbox, publication: publisher}
}

func now() time.Time { return time.Now().UTC().Truncate(time.Microsecond) }
