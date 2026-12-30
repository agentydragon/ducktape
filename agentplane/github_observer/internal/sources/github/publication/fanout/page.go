package fanout

import (
	"context"
	"encoding/json"

	"github.com/agentydragon/ducktape/agentplane/github_observer/internal/transaction"
)

// entry is one event bound for the Session's mailbox, named by its source event key.
type entry struct {
	batchable bool
	key       string
	payload   json.RawMessage
}

// page is what one recording appends to the Session mailbox and what it records once they are appended.
// Reading a page writes nothing: the entries are appended first, then each commit runs in the checkpoint
// transaction, so a crash in between repeats an idempotent append.
type page struct {
	entries []entry
	// more says a source filled its page, so the subscription is due again at once.
	more    bool
	commits []func(ctx context.Context, tx transaction.Tx) error
}

func (p *page) add(other page) {
	p.entries = append(p.entries, other.entries...)
	p.more = p.more || other.more
	p.commits = append(p.commits, other.commits...)
}
