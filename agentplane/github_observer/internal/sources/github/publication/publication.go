// Package publication publishes committed GitHub source changes to source workers.
package publication

import (
	"context"
	"database/sql"
	"log/slog"
	"sync"
	"time"

	"github.com/agentydragon/ducktape/agentplane/github_observer/internal/sqlcdb"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"

	"github.com/agentydragon/ducktape/agentplane/github_observer/internal/transaction"
	"github.com/agentydragon/ducktape/agentplane/github_observer/internal/wakeup"
	"github.com/agentydragon/ducktape/agentplane/postgres"
	githubmodel "github.com/agentydragon/ducktape/agentplane/subscriptions/github/model"
)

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
	Subjects  []Subject
	Revisions []Revision
	// Bases also affect PRs whose base is unknown or was invalidated by a racing refresh.
	Bases []Subject
	All   bool
	// CIEvent is only a prediction hint. Direct links can make earlier events readable too.
	CIEvent githubmodel.EventName
}

func ForSubject(s Subject) Changes { return Changes{Subjects: []Subject{s}} }

// Publish locks subscriptions in ID order before deciding whether a write can be skipped.
// A worker that races the publication must see its facts or get a generation bump. An already-due
// row also needs a write to record its first predicted wake.
func Publish(ctx context.Context, tx transaction.Tx, appID int64, changes Changes) error {
	started := time.Now()
	defer func() { tx.Phase(ctx, transaction.PhaseWake, time.Since(started)) }()
	if !changes.All && len(changes.Subjects) == 0 && len(changes.Revisions) == 0 && len(changes.Bases) == 0 {
		return nil
	}
	params := sqlcdb.PublishParams{
		GithubAppID: sql.NullInt64{Int64: appID, Valid: true},
		WakeAll:     changes.All, ObservedAt: now(), CiEvent: string(changes.CIEvent),
	}
	for _, subject := range changes.Subjects {
		params.SubjectRepos = append(params.SubjectRepos, subject.RepositoryID)
		params.SubjectKinds = append(params.SubjectKinds, subject.Kind)
		params.SubjectKeys = append(params.SubjectKeys, subject.Key)
	}
	for _, revision := range changes.Revisions {
		params.RevisionRepos = append(params.RevisionRepos, revision.RepositoryID)
		params.RevisionShas = append(params.RevisionShas, revision.SHA)
	}
	for _, base := range changes.Bases {
		params.BaseRepos = append(params.BaseRepos, base.RepositoryID)
		params.BaseKeys = append(params.BaseKeys, base.Key)
	}
	publishRow, err := tx.Queries.Publish(ctx, params)
	if err != nil {
		return err
	}
	tx.AddWakeCounts(publishRow.Matched, publishRow.Scheduled)
	if publishRow.Matched == 0 {
		return nil
	}
	return postgres.Notify(ctx, tx, wakeup.WorkChannel, "")
}

var eventShadowPages = sync.OnceValue(func() metric.Int64Counter {
	const name = "agentplane_github_observer_event_shadow_pages_total"
	counter, err := otel.Meter("agentplane/github_observer/github").Int64Counter(name,
		metric.WithDescription("Committed pages by predicted wake and actual eligible mailbox entries"))
	if err != nil {
		slog.Warn("cannot create GitHub shadow counter", "name", name, "error", err)
	}
	return counter
})

// ObservePage compares the union of candidates since the last complete drain with a real worker page.
// An unrelated trigger may also have made the subscription due. Investigate discrepancies before narrowing
// wakes by CI event.
func ObservePage(ctx context.Context, candidate, matched bool) {
	if c := eventShadowPages(); c != nil {
		c.Add(context.WithoutCancel(ctx), 1, metric.WithAttributes(attribute.Bool("candidate", candidate), attribute.Bool("matched", matched)))
	}
}

func now() time.Time { return time.Now().UTC().Truncate(time.Microsecond) }
