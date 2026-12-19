// Package publication publishes committed GitHub source changes to source workers.
package publication

import (
	"context"
	"encoding/json"
	"log/slog"
	"sync"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"

	githubmodel "github.com/agentydragon/ducktape/agentplane/notification_service/internal/sources/github/model"
	"github.com/agentydragon/ducktape/agentplane/notification_service/internal/transaction"
	"github.com/agentydragon/ducktape/agentplane/notification_service/internal/wakeup"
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
	err = tx.QueryRowContext(ctx, `
		WITH direct AS (
			SELECT * FROM jsonb_to_recordset($2::jsonb->'subjects') AS d("RepositoryID" bigint, "Kind" text, "Key" text)
		), revisions AS (
			SELECT * FROM jsonb_to_recordset($2::jsonb->'revisions') AS r("RepositoryID" bigint, "SHA" text)
		), bases AS (
			SELECT * FROM jsonb_to_recordset($2::jsonb->'bases') AS b("RepositoryID" bigint, "Key" text)
		), candidates AS MATERIALIZED (
			SELECT s.id, link.named FROM subscription s
			CROSS JOIN LATERAL (SELECT EXISTS (
				SELECT 1 FROM direct d WHERE (d."RepositoryID", d."Kind", d."Key") =
					(s.github_repository_id, s.github_subject_kind, s.github_subject_key)) AS named) link
			WHERE s.github_app_id = $1 AND s.expires_at > now()
				AND ($3 OR link.named
				OR EXISTS (
					SELECT 1 FROM revisions h
					JOIN github_subject_revision r ON r.repository_id = h."RepositoryID" AND r.sha = h."SHA"
					WHERE (r.repository_id, r.kind, r.subject_key) =
						(s.github_repository_id, s.github_subject_kind, s.github_subject_key))
				OR (s.github_subject_kind = 'pull_request' AND EXISTS (
					SELECT 1 FROM bases b
					JOIN github_subject subject ON subject.repository_id = b."RepositoryID"
						AND subject.kind = 'pull_request' AND subject.subject_key = s.github_subject_key
					LEFT JOIN github_pull_request p ON p.repository_id = subject.repository_id AND p.number::text = subject.subject_key
					WHERE b."RepositoryID" = s.github_repository_id AND (subject.claim IS NOT NULL
						OR subject.last_success_at IS NULL OR p.number IS NULL OR (p.state = 'OPEN' AND p.base_ref = b."Key")))))
		), locked AS MATERIALIZED (
			SELECT s.id, s.next_attempt, s.error, s.claim IS NOT NULL AS claimed,
				s.github_shadow_candidate,
				CASE WHEN $4 = 'targeted' THEN
					$3 OR $6::text = '' OR s.github_ci_events IS NULL OR $6 = ANY(s.github_ci_events)
					OR (c.named AND cardinality(s.github_ci_events) > 0)
				ELSE c.id IS NOT NULL END AS candidate
			FROM subscription s LEFT JOIN candidates c ON c.id = s.id
			WHERE s.github_app_id = $1 AND s.expires_at > now()
				AND ($4 <> 'targeted' OR c.id IS NOT NULL)
			ORDER BY s.id FOR UPDATE OF s
		), woken AS (
			SELECT *, ($4 IN ('', 'app') OR claimed
				OR (error IS NULL AND (next_attempt IS NULL OR next_attempt > $5))
				OR ($4 = 'shadow' AND (github_shadow_candidate IS NULL
					OR (candidate AND NOT github_shadow_candidate)))) AS wake
			FROM locked
		), updated AS (
			UPDATE subscription s SET generation = s.generation + woken.wake::int,
				next_attempt = CASE WHEN s.error IS NOT NULL THEN s.next_attempt ELSE least(s.next_attempt, $5) END,
				due_reason = CASE WHEN s.error IS NULL AND (s.next_attempt IS NULL OR s.next_attempt > $5)
					THEN 'wake' ELSE s.due_reason END,
				due_reason_at = CASE WHEN s.error IS NULL AND (s.next_attempt IS NULL OR s.next_attempt > $5)
					THEN $5 ELSE s.due_reason_at END,
				github_shadow_candidate = CASE WHEN $4 IN ('shadow', 'targeted')
					THEN coalesce(s.github_shadow_candidate, false) OR woken.candidate END
			FROM woken WHERE s.id = woken.id AND (woken.wake
				-- Promote an open comparison window without scheduling more work.
				OR ($4 = 'targeted' AND woken.candidate AND woken.github_shadow_candidate IS FALSE))
			RETURNING woken.wake, woken.next_attempt AS previous_next_attempt, woken.error AS previous_error
		)
		SELECT count(*), count(*) FILTER (WHERE previous_error IS NULL
			AND (previous_next_attempt IS NULL OR previous_next_attempt > $5)) FROM updated WHERE wake`,
		appID, string(payload), changes.All || a.Mode == "" || a.Mode == "app", a.Mode, now(), string(changes.CIEvent)).Scan(&selected, &rescheduled)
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
		counter, err := otel.Meter("agentplane/notification_service/github").Int64Counter(name,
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
