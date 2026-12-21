package fanout

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/agentydragon/ducktape/agentplane/github_observer/internal/sources"
	githubfilters "github.com/agentydragon/ducktape/agentplane/github_observer/internal/sources/github/filters"
	githubmodel "github.com/agentydragon/ducktape/agentplane/notifications/github/model" // Distinguishes GitHub-owned types from common notification model types.

	githubstate "github.com/agentydragon/ducktape/agentplane/github_observer/internal/sources/github/state" // Distinguishes GitHub persistence from local state values.

	"github.com/agentydragon/ducktape/agentplane/github_observer/internal/mailbox"
	"github.com/agentydragon/ducktape/agentplane/github_observer/internal/subscriptionstore"
	"github.com/agentydragon/ducktape/agentplane/github_observer/internal/transaction"
	"github.com/agentydragon/ducktape/agentplane/github_observer/internal/wakeup"
	"github.com/agentydragon/ducktape/agentplane/postgres"
	"github.com/google/uuid"
)

// DeliveryPageSize is how many deliveries one Deliveries call returns at most. A full page means
// there may be more.
const DeliveryPageSize = githubmodel.DeliveryPageSize

// Match is what decides which stored deliveries a GitHub subscription is owed.
type Match struct {
	SubscriptionID uuid.UUID
	// Subject is the subject followed, in the repository the subscription is bound to.
	Subject githubstate.SubjectKey
	Filters []githubmodel.EventFilter
	// Observation selection controls raw suppression for native commit events. Explicit check-run action filters
	// keep matching raw webhook actions and do not select generated check-run facts.
	Observations githubmodel.CommitObservationSelection
	// Fence is the subscription's bound installation and repository.
	Fence githubstate.AccessFence
}

// Delivery is a stored delivery that matched, with the identity of its entry.
type Delivery struct {
	// Position is the delivery's place in the log, which the subscription's checkpoint moves past.
	Position int64
	Event    githubmodel.WebhookEvent
	Fact     json.RawMessage
	// ReceivedAt is when the webhook was stored.
	ReceivedAt time.Time
	// ProviderUpdatedAt is the updated_at GitHub sent on the event's object, when the event has one and it is
	// plausible: no more than a day before receipt, nor after it.
	ProviderUpdatedAt *time.Time
}

// providerUpdatedAt picks the object whose updated_at an event carries. Push and ref events have none: a head
// commit's timestamp is its author's clock.
const providerUpdatedAt = `(CASE d.event
		WHEN 'pull_request' THEN github_legacy_projection(d.fact_json) #>> '{pull_request,updated_at}'
		WHEN 'issue_comment' THEN github_legacy_projection(d.fact_json) #>> '{comment,updated_at}'
		WHEN 'pull_request_review_comment' THEN github_legacy_projection(d.fact_json) #>> '{comment,updated_at}'
		WHEN 'issues' THEN github_legacy_projection(d.fact_json) #>> '{issue,updated_at}'
		WHEN 'check_run' THEN github_legacy_projection(d.fact_json) #>> '{check_run,updated_at}'
		WHEN 'check_suite' THEN github_legacy_projection(d.fact_json) #>> '{check_suite,updated_at}'
		WHEN 'workflow_run' THEN github_legacy_projection(d.fact_json) #>> '{workflow_run,updated_at}'
		WHEN 'status' THEN github_legacy_projection(d.fact_json) ->> 'updated_at'
	END)::timestamptz`

// Deliveries returns the next compact-fact deliveries, by position, that the subscription is owed and has not
// been given: those after its start position, of its App, from its bound installation and repository, selected by its
// filters, and about its subject. Legacy receipts marked with JSON null are retained but not matched. A delivery
// is about the subject if it names it, or, for a commit event, if it is for a commit the subject has been seen at.
// A commit subject is only ever matched the second way.
func (c *Coordinator) Deliveries(ctx context.Context, match Match) ([]Delivery, error) {
	if len(match.Filters) == 0 || match.Fence.Key.RepositoryID != match.Subject.RepositoryID {
		return nil, errors.New("a GitHub match needs filters and its repository fence")
	}
	started := time.Now()
	defer func() {
		transaction.RecordPhase(ctx, transaction.OperationPagePreparation, transaction.PhaseRawMatching, time.Since(started))
	}()
	family := matchingEventFamily(match.Filters)
	args := githubfilters.Args{
		match.Subject.RepositoryID,     // $1
		match.Subject.Kind,             // $2
		match.Subject.Key,              // $3
		match.SubscriptionID,           // $4
		match.Fence.Key.AppID,          // $5
		match.Fence.Key.InstallationID, // $6
		DeliveryPageSize,               // $7
	}
	comments := githubmodel.SelectedCommentEvents(match.Filters)
	selected := make([]string, len(match.Filters))
	for i, filter := range match.Filters {
		selected[i] = "(" + args.EventClause(filter, "d.event", "d.action")
		if match.Subject.Kind == "pull_request" {
			switch filter.Event {
			case githubmodel.EventIssueComment, githubmodel.EventPullRequestReviewComment:
				if slices.Contains(comments, filter.Event) {
					selected[i] += " AND (d.comment_covered_through IS NULL OR d.comment_covered_through < (SELECT github_comments_since FROM subscription WHERE id = $4))"
				}
			case githubmodel.EventPullRequestReview:
				selected[i] += " AND NOT d.pr_normalized"
			case githubmodel.EventPullRequest:
				if filter.Actions == nil {
					selected[i] += " AND NOT d.pr_normalized"
				} else {
					selected[i] += " AND NOT (d.pr_normalized AND d.action = d.pr_normalized_action)"
				}
			}
		}
		selected[i] += ")"
	}
	ci := githubmodel.SelectedCIEvents(match.Filters)
	for i, event := range ci {
		ci[i] = args.Add(event)
	}
	start := `(SELECT github_start_position FROM subscription WHERE id = $4)`
	var candidate, about string
	from := "github_delivery d"
	if match.Subject.Kind == "branch" && len(ci) > 0 {
		// For a busy branch, the delivery index can produce a full page long before
		// visiting all retained revisions. Keep this path ordered by delivery position.
		about = `AND (EXISTS (
			SELECT 1 FROM github_delivery_subject ds
			WHERE ds.delivery_position = d.position AND ds.repository_id = $1
				AND ds.kind = $2 AND ds.subject_key = $3
		) OR (d.event IN (` + strings.Join(ci, ", ") + `) AND EXISTS (
			SELECT 1 FROM github_subject_revision r
			WHERE r.repository_id = $1 AND r.kind = $2 AND r.subject_key = $3
				AND r.sha = d.head_sha
		)))`
	} else {
		candidates := make([]string, 0, 2)
		if match.Subject.Kind != "commit" {
			candidates = append(candidates, `SELECT d.position
				FROM github_delivery_subject ds
				JOIN github_delivery d ON d.position = ds.delivery_position
				WHERE ds.repository_id = $1 AND ds.kind = $2 AND ds.subject_key = $3
					AND d.app_id = $5 AND d.position > `+start)
		}
		if len(ci) > 0 {
			candidates = append(candidates, `SELECT ci.position
				FROM github_subject_revision r
				JOIN github_delivery ci ON ci.app_id = $5 AND ci.repository_id = r.repository_id AND ci.head_sha = r.sha
				WHERE r.repository_id = $1 AND r.kind = $2 AND r.subject_key = $3
					AND ci.event IN (`+strings.Join(ci, ", ")+`) AND ci.position > `+start)
		}
		if len(candidates) == 0 {
			return nil, nil
		}

		// Deduplicate direct and CI matches before applying the shared predicates and page limit.
		// A branch with only ref events has one candidate arm; inlining lets the planner
		// use the event index and page limit alongside its subject link.
		materialization := " MATERIALIZED"
		if match.Subject.Kind == "branch" {
			materialization = ""
		}
		candidate = "WITH candidate AS" + materialization + " (" + strings.Join(candidates, " UNION ") + ")"
		from = "candidate c JOIN github_delivery d ON d.position = c.position"
	}
	excludeNormalizedCommit := ""
	if match.Subject.Kind == "pull_request" {
		var excluded []string
		if match.Observations.CheckRuns {
			excluded = append(excluded, `(d.commit_normalized AND d.event = 'check_run')`)
		}
		if match.Observations.CommitStatuses {
			excluded = append(excluded, `(d.commit_normalized AND d.event = 'status')`)
		}
		if len(excluded) > 0 {
			excludeNormalizedCommit = "AND NOT (" + strings.Join(excluded, " OR ") + ")"
		}
	}
	rows, err := c.db.QueryContext(ctx, candidate+`
		SELECT d.position, d.app_id, d.delivery_id, d.repository_id, d.event, d.action, d.fact_json, d.received_at,
			CASE WHEN `+providerUpdatedAt+` BETWEEN d.received_at - interval '1 day' AND d.received_at
				THEN `+providerUpdatedAt+` END
		FROM `+from+`
		WHERE d.app_id = $5
			AND json_typeof(d.fact_json) <> 'null'
			AND d.repository_id = $1 AND d.installation_id = $6
			AND (`+strings.Join(selected, " OR ")+`)
			`+excludeNormalizedCommit+`
			`+about+`
			AND d.position > `+start+`
			AND NOT EXISTS (SELECT 1 FROM github_subscription_delivery given
				WHERE given.subscription_id = $4 AND given.delivery_position = d.position)
		ORDER BY d.position LIMIT $7`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var deliveries []Delivery
	for rows.Next() {
		var delivery Delivery
		var event string
		var action sql.NullString
		var payload []byte
		var providerUpdated sql.NullTime
		if err := rows.Scan(&delivery.Position, &delivery.Event.AppID, &delivery.Event.DeliveryID,
			&delivery.Event.RepositoryID, &event, &action, &payload, &delivery.ReceivedAt, &providerUpdated); err != nil {
			return nil, err
		}
		if providerUpdated.Valid {
			delivery.ProviderUpdatedAt = &providerUpdated.Time
		}
		delivery.Event.Event = githubmodel.EventName(event)
		if action.Valid {
			delivery.Event.Action = &action.String
		}
		delivery.Fact = payload
		deliveries = append(deliveries, delivery)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	transaction.RecordMatch(ctx, family, len(deliveries))
	return deliveries, nil
}

func matchingEventFamily(filters []githubmodel.EventFilter) transaction.EventFamily {
	var family transaction.EventFamily
	for _, filter := range filters {
		current := githubEventFamily(string(filter.Event))
		if family == transaction.EventFamilyUnknown {
			family = current
			continue
		}
		if family != current {
			return transaction.EventFamilyOther
		}
	}
	return family
}

// Recording is the outcome of matching a GitHub subscription, to be recorded under the worker's claim.
type Recording struct {
	SubscriptionID uuid.UUID
	// Generation is the subscription's when it was read. Ingress since moves it on.
	Generation int64
	Matched    []Delivery
	Filters    []githubmodel.EventFilter
	// More says the page was full: the subscription is due again at once.
	More bool
	// Fence and SubjectGeneration guard the access and subject used to read this page.
	Fence             githubstate.AccessFence
	Subject           githubstate.SubjectKey
	SubjectGeneration int64
	// RetryAt is when pending work should resume after this page, if any, and RetryReason why.
	RetryAt     *time.Time
	RetryReason subscriptionstore.DueReason
	// DueReason is why this read was due.
	DueReason subscriptionstore.DueReason
}

// recordingCheck is what a Recording is checked against: the subscription and the grants it was read under.
type recordingCheck struct {
	// skip says the subscription expired, so there is nothing to do for it. Otherwise
	// current says the access fence and the subject refresh still hold, so the recording may be written.
	current, skip   bool
	shadowCandidate sql.NullBool
	generation      int64
}

func (recording Recording) lockAndCheckTx(ctx context.Context, tx transaction.Tx, claim subscriptionstore.Claim) (recordingCheck, error) {
	if err := githubstate.Lock(ctx, tx); err != nil {
		return recordingCheck{}, err
	}
	return recording.checkTx(ctx, tx, claim)
}

// checkTx runs under the GitHub lock before appending, before checkpointing and after scheduling.
func (recording Recording) checkTx(ctx context.Context, tx transaction.Tx, claim subscriptionstore.Claim) (recordingCheck, error) {
	var check recordingCheck
	var expiresAt time.Time
	var binding githubstate.AccessKey
	err := subscriptionstore.FenceClaimRow(ctx, tx, claim,
		"generation", "expires_at", "github_shadow_candidate",
		"github_app_id", "github_installation_id", "github_repository_id").Scan(
		&check.generation, &expiresAt, &check.shadowCandidate,
		&binding.AppID, &binding.InstallationID, &binding.RepositoryID)
	if errors.Is(err, subscriptionstore.ErrClaimLost) {
		return recordingCheck{}, err
	}
	if err != nil {
		return recordingCheck{}, fmt.Errorf("subscription %s: %w", recording.SubscriptionID, err)
	}
	if recording.SubscriptionID != claim.SubscriptionID {
		return recordingCheck{}, fmt.Errorf("recording for subscription %s under the claim of %s", recording.SubscriptionID, claim.SubscriptionID)
	}
	if !expiresAt.After(now()) {
		check.skip = true
		return check, nil
	}
	subjectGeneration, err := githubstate.SubjectGenerationTx(ctx, tx, recording.Subject)
	if err != nil {
		return recordingCheck{}, err
	}
	if binding == recording.Fence.Key && binding.RepositoryID == recording.Subject.RepositoryID && subjectGeneration == recording.SubjectGeneration {
		check.current, err = recording.Fence.ValidTx(ctx, tx)
		// The original deadline still applies even if another worker renewed access.
		check.current = check.current && recording.Fence.ValidUntil.After(now())
	}
	return check, err
}

// Record checks the page before appending and again before advancing the checkpoint.
// The Dispatcher appends run between transactions. A failed checkpoint leaves those
// entries in the mailbox, so retrying the page relies on idempotent appends.
func (c *Coordinator) Record(ctx context.Context, claim subscriptionstore.Claim, recording Recording) error {
	var allowed recordingCheck
	var pending page
	if err := c.runner.RunNamed(ctx, transaction.OperationPagePreparation, func(tx transaction.Tx) error {
		var err error
		allowed, err = recording.lockAndCheckTx(ctx, tx, claim)
		if err != nil || !allowed.current {
			return err
		}
		pending, err = recording.readPending(ctx, tx)
		return err
	}); err != nil {
		return err
	}
	appendedAt := make([]time.Time, len(recording.Matched))
	if allowed.current {
		entries := make([]entry, 0, len(recording.Matched)+len(pending.entries))
		for _, delivery := range recording.Matched {
			entries = append(entries, entry{key: delivery.Event.SourceEventKey(), payload: delivery.Fact})
		}
		for i, e := range append(entries, pending.entries...) {
			if err := mailbox.Append(ctx, c.mailbox, mailbox.Event{
				Provider:       "github",
				SourceEventKey: e.key,
				SubscriptionID: recording.SubscriptionID,
				Payload:        e.payload,
			}); err != nil {
				return sources.MailboxFailure(ctx, err)
			}
			if i < len(appendedAt) {
				appendedAt[i] = time.Now()
			}
		}
	}
	checkpointStarted := time.Now()
	defer func() {
		transaction.RecordPhase(ctx, transaction.OperationCheckpoint, transaction.PhaseCheckpointWork, time.Since(checkpointStarted))
	}()
	checkpointed, lapsed := false, false
	err := c.runner.RunNamed(ctx, transaction.OperationCheckpoint, func(tx transaction.Tx) error {
		lapsed = false
		check, err := recording.lockAndCheckTx(ctx, tx, claim)
		if err != nil || check.skip {
			return err
		}
		if !check.current || !allowed.current {
			due := now()
			if err := c.subscriptions.ScheduleSourceTx(ctx, tx, recording.SubscriptionID, &due, subscriptionstore.DueContinuation); err != nil {
				return err
			}
			lapsed = true
			return postgres.Notify(ctx, tx, wakeup.WorkChannel, "")
		}
		for _, delivery := range recording.Matched {
			if _, err := tx.ExecContext(ctx, `INSERT INTO github_subscription_delivery (subscription_id, delivery_position)
				VALUES ($1, $2) ON CONFLICT DO NOTHING`, recording.SubscriptionID, delivery.Position); err != nil {
				return err
			}
		}
		for _, commit := range pending.commits {
			if err := commit(ctx, tx); err != nil {
				return err
			}
		}
		// Ingress that committed since the subscription was read must not be overwritten by an idle schedule.
		next, reason := recording.RetryAt, recording.RetryReason
		drained := !recording.More && !pending.more && check.generation == recording.Generation
		if !drained {
			due := now()
			next, reason = &due, subscriptionstore.DueContinuation
		}
		if err := c.subscriptions.GitHubSucceededTx(ctx, tx, recording.SubscriptionID, next, reason, now(), drained, githubmodel.SelectedCIEvents(recording.Filters)); err != nil {
			return err
		}
		// A page that lapsed during scheduling must roll back its checkpoint and schedule together.
		final, err := recording.checkTx(ctx, tx, claim)
		if err != nil {
			return err
		}
		if !final.current || final.generation != check.generation {
			return &githubstate.RefreshDeferredError{Until: now()}
		}
		checkpointed = true
		return postgres.Notify(ctx, tx, wakeup.WorkChannel, "")
	})
	if err == nil && lapsed {
		c.RecordPass(ctx, recording.DueReason, PassLapsed)
	}
	if err == nil && checkpointed {
		outcome := PassEmpty
		if len(recording.Matched)+len(pending.entries) > 0 {
			outcome = PassDelivered
		}
		c.RecordPass(ctx, recording.DueReason, outcome)
		for i, delivery := range recording.Matched {
			c.recordDeliveryLatency(ctx, delivery, appendedAt[i])
		}
	}
	if err == nil && checkpointed && (c.publication.Mode == "shadow" || c.publication.Mode == "targeted") && allowed.shadowCandidate.Valid {
		matched := len(recording.Matched) + len(pending.entries)
		c.publication.ObservePage(ctx, allowed.shadowCandidate.Bool, matched > 0)
		if matched > 0 && !allowed.shadowCandidate.Bool {
			slog.WarnContext(ctx, "GitHub shadow routing missed a nonempty page", "subscription_id", recording.SubscriptionID,
				"wake_mode", c.publication.Mode, "generation", recording.Generation, "raw", len(recording.Matched), "generated", len(pending.entries))
		}
	}
	return err
}
