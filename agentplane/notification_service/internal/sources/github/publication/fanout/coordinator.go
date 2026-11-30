// Package fanout matches committed GitHub facts and publishes them to inboxes.
package fanout

import (
	"database/sql"
	"time"

	inboxstore "github.com/agentydragon/ducktape/agentplane/notification_service/internal/inbox"
	"github.com/agentydragon/ducktape/agentplane/notification_service/internal/mailbox"
	"github.com/agentydragon/ducktape/agentplane/notification_service/internal/transaction"
)

type Coordinator struct {
	db      *sql.DB
	runner  *transaction.Runner
	inboxes *inboxstore.Store
	// mailbox receives the events the Session Dispatcher stores for each Session.
	mailbox mailbox.Appender
}

func New(db *sql.DB, runner *transaction.Runner, inboxes *inboxstore.Store, mailbox mailbox.Appender) *Coordinator {
	return &Coordinator{db: db, runner: runner, inboxes: inboxes, mailbox: mailbox}
}

func now() time.Time { return time.Now().UTC().Truncate(time.Microsecond) }
