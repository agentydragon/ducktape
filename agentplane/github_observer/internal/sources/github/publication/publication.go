// Package publication publishes committed GitHub source changes to source workers.
package publication

import (
	"context"
	"database/sql"
	"encoding/json"
	"log/slog"
	"sync"
	"time"

	"github.com/agentydragon/ducktape/agentplane/github_observer/internal/sqlcdb"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"

	"github.com/agentydragon/ducktape/agentplane/github_observer/internal/transaction"
	"github.com/agentydragon/ducktape/agentplane/github_observer/internal/wakeup"
	githubmodel "github.com/agentydragon/ducktape/agentplane/notifications/github/model"
	"github.com/agentydragon/ducktape/agentplane/postgres"
)

// Mode is validated at startup. An unconfigured adapter keeps the legacy App-wide schedule.
type Adapter struct{ Mode string }

type Subject struct {
	RepositoryID int64
	Kind, Key    string
}

type Revision struct {
	RepositoryID int64
	SHA          string
}

// Changes describes facts a transaction may have made readable. Only workers evaluate grants and filters.
type Changes struct {
	Subjects  []Subject  `json:"subjects,omitempty"`
	Revisions []Revision `json:"revisions,omitempty"`
	// Bases also affect PRs whose base is unknown or was invalidated by a racing refresh.
	Bases []Subject `json:"bases,omitempty"`
	All   bool      `json:"-"`
	// CIEvent is only a shadow hint. Direct links can make earlier events readable too.
	CIEvent githubmodel.EventName `json:"-"`
}

func ForSubject(s Subject) Changes { return Changes{Subjects: []Subject{s}} }

// Publish locks subscriptions in ID order before deciding whether a write can be skipped.
// A worker that races the publication must see its facts or get a generation bump. In shadow
// mode an already-due row also needs a write to open the window or record its first candidate.
func (a Adapter) Publish(ctx context.Context, tx transaction.Tx, appID int64, changes Changes) error {
	started := time.Now()
	defer func() { tx.Phase(ctx, transaction.PhaseWake, time.Since(started)) }()
	if a.Mode == "targeted" && !changes.All && len(changes.Subjects) == 0 && len(changes.Revisions) == 0 && len(changes.Bases) == 0 {
		return nil
	}
	payload, err := json.Marshal(changes)
	if err != nil {
		return err
	}
	var selected, rescheduled int64
	publishRow, err := tx.Queries.Publish(ctx, sqlcdb.PublishParams{
		GithubAppID: sql.NullInt64{Int64: appID, Valid: true},
		Column2:     payload,
		Column3:     changes.All || a.Mode == "" || a.Mode == "app",
		Column4:     a.Mode,
		Column5:     now(),
		Column6:     string(changes.CIEvent),
	})
	selected = publishRow.Count
	rescheduled = publishRow.Count_2
	if err != nil {
		return err
	}
	tx.AddWakeCounts(selected, rescheduled)
	if selected == 0 {
		return nil
	}
	return postgres.Notify(ctx, tx, wakeup.WorkChannel, "")
}

var (
	shadowPages      = shadowCounter("agentplane_notifications_github_shadow_pages_total")
	eventShadowPages = shadowCounter("agentplane_notifications_github_event_shadow_pages_total")
)

func shadowCounter(name string) func() metric.Int64Counter {
	return sync.OnceValue(func() metric.Int64Counter {
		counter, err := otel.Meter("agentplane/github_observer/github").Int64Counter(name,
			metric.WithDescription("Committed pages by predicted wake and actual eligible mailbox entries"))
		if err != nil {
			slog.Warn("cannot create GitHub shadow counter", "name", name, "error", err)
		}
		return counter
	})
}

// ObservePage compares the union of candidates since the last complete drain with a real worker page.
// An unrelated trigger may also have made the subscription due. Investigate discrepancies before cutover.
func (a Adapter) ObservePage(ctx context.Context, candidate, matched bool) {
	counter := shadowPages
	if a.Mode == "targeted" {
		counter = eventShadowPages
	}
	if c := counter(); c != nil {
		c.Add(context.WithoutCancel(ctx), 1, metric.WithAttributes(attribute.Bool("candidate", candidate), attribute.Bool("matched", matched)))
	}
}

func now() time.Time { return time.Now().UTC().Truncate(time.Microsecond) }
