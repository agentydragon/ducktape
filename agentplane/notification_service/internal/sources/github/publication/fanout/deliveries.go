package fanout

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"time"

	"github.com/agentydragon/ducktape/agentplane/notification_service/internal/sources"
	githubmodel "github.com/agentydragon/ducktape/agentplane/notification_service/internal/sources/github/model" // Distinguishes GitHub-owned types from common notification model types.

	githubstate "github.com/agentydragon/ducktape/agentplane/notification_service/internal/sources/github/state" // Distinguishes GitHub persistence from local state values.

	"github.com/agentydragon/ducktape/agentplane/notification_service/internal/mailbox"
	"github.com/agentydragon/ducktape/agentplane/notification_service/internal/subscriptionstore"
	"github.com/agentydragon/ducktape/agentplane/notification_service/internal/transaction"
	"github.com/agentydragon/ducktape/agentplane/notification_service/internal/wakeup"
	"github.com/agentydragon/ducktape/agentplane/postgres"
	"github.com/google/uuid"
)

// DeliveryPageSize is how many deliveries one Deliveries call returns at most. A full page means
// there may be more.
const DeliveryPageSize = githubmodel.DeliveryPageSize

// Match is what decides which stored deliveries a GitHub subscription is owed.
type Match struct {
	SubscriptionID uuid.UUID
	AppID          int64
	// Subject is the subject followed, in the repository the subscription is bound to.
	Subject githubstate.SubjectKey
	Filters []githubmodel.EventFilter
	// Observation selection controls raw suppression for native commit events. Explicit check-run action filters
	// keep matching raw webhook actions and do not select generated check-run facts.
	ObserveCheckRuns      bool
	ObserveCommitStatuses bool
	// Fences are the grants the subscription may read under: a delivery of a repository outside them is not
	// owed, however it matches.
	Fences []githubstate.AccessFence
}

// Delivery is a stored delivery that matched, with the identity of its entry.
type Delivery struct {
	// Position is the delivery's place in the log, which the subscription's checkpoint moves past.
	Position int64
	Event    githubmodel.WebhookEvent
	Fact     json.RawMessage
}

// argList collects query arguments and names each by its placeholder.
type argList []any

func (a *argList) add(value any) string {
	*a = append(*a, value)
	return "$" + strconv.Itoa(len(*a))
}

// Deliveries returns the next compact-fact deliveries, by position, that the subscription is owed and has not
// been given: those after its start position, of its App, of a repository it reads under a fence, selected by its
// filters, and about its subject. Legacy receipts marked with JSON null are retained but not matched. A delivery
// is about the subject if it names it, or, for a commit event, if it is for a commit the subject has been seen at.
// A commit subject is only ever matched the second way.
func (c *Coordinator) Deliveries(ctx context.Context, match Match) ([]Delivery, error) {
	if len(match.Filters) == 0 || len(match.Fences) == 0 {
		return nil, errors.New("a GitHub match needs filters and fences")
	}
	started := time.Now()
	defer func() {
		transaction.RecordPhase(ctx, transaction.OperationPagePreparation, transaction.PhaseRawMatching, time.Since(started))
	}()
	family := matchingEventFamily(match.Filters)
	var args argList
	accessible := make([]string, len(match.Fences))
	for i, fence := range match.Fences {
		accessible[i] = fmt.Sprintf("(d.repository_id = %s AND d.installation_id = %s)",
			args.add(fence.Key.RepositoryID), args.add(fence.Key.InstallationID))
	}
	selected := make([]string, len(match.Filters))
	for i, filter := range match.Filters {
		selected[i] = "(d.event = " + args.add(string(filter.Event))
		if filter.Actions != nil {
			actions := make([]string, len(filter.Actions))
			for j, action := range filter.Actions {
				actions[j] = args.add(action)
			}
			selected[i] += " AND d.action IN (" + strings.Join(actions, ", ") + ")"
		}
		if match.Subject.Kind == "pull_request" {
			switch filter.Event {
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
	selectedCIEvents := make(map[githubmodel.EventName]struct{})
	for _, filter := range match.Filters {
		selectedCIEvents[filter.Event] = struct{}{}
	}
	ci := make([]string, 0, len(selectedCIEvents))
	for _, event := range githubmodel.CIEvents() {
		if _, selected := selectedCIEvents[event]; selected {
			ci = append(ci, args.add(string(event)))
		}
	}
	repository, kind, key := args.add(match.Subject.RepositoryID), args.add(match.Subject.Kind), args.add(match.Subject.Key)
	subscription := args.add(match.SubscriptionID)
	app := args.add(match.AppID)
	start := `(SELECT github_start_position FROM subscription WHERE id = ` + subscription + `)`
	var candidate, about string
	from := "github_delivery d"
	if match.Subject.Kind == "branch" && len(ci) > 0 {
		// For a busy branch, the delivery index can produce a full page long before
		// visiting all retained revisions. Keep this path ordered by delivery position.
		about = `AND (EXISTS (
			SELECT 1 FROM github_delivery_subject ds
			WHERE ds.delivery_position = d.position AND ds.repository_id = ` + repository + `
				AND ds.kind = ` + kind + ` AND ds.subject_key = ` + key + `
		) OR (d.event IN (` + strings.Join(ci, ", ") + `) AND EXISTS (
			SELECT 1 FROM github_subject_revision r
			WHERE r.repository_id = ` + repository + ` AND r.kind = ` + kind + ` AND r.subject_key = ` + key + `
				AND r.head_repository_id = d.repository_id AND r.sha = d.head_sha
		)))`
	} else {
		candidates := make([]string, 0, 2)
		if match.Subject.Kind != "commit" {
			candidates = append(candidates, `SELECT d.position
				FROM github_delivery_subject ds
				JOIN github_delivery d ON d.position = ds.delivery_position
				WHERE ds.repository_id = `+repository+` AND ds.kind = `+kind+` AND ds.subject_key = `+key+`
					AND d.app_id = `+app+` AND d.position > `+start)
		}
		if len(ci) > 0 {
			candidates = append(candidates, `SELECT ci.position
				FROM github_subject_revision r
				JOIN github_delivery ci ON ci.app_id = `+app+` AND ci.repository_id = r.head_repository_id AND ci.head_sha = r.sha
				WHERE r.repository_id = `+repository+` AND r.kind = `+kind+` AND r.subject_key = `+key+`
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
		if match.ObserveCheckRuns {
			excluded = append(excluded, `(d.commit_normalized AND d.event = 'check_run')`)
		}
		if match.ObserveCommitStatuses {
			excluded = append(excluded, `(d.commit_normalized AND d.event = 'status')`)
		}
		if len(excluded) > 0 {
			excludeNormalizedCommit = "AND NOT (" + strings.Join(excluded, " OR ") + ")"
		}
	}
	rows, err := c.db.QueryContext(ctx, candidate+`
		SELECT d.position, d.app_id, d.delivery_id, d.repository_id, d.event, d.action, d.fact
		FROM `+from+`
		WHERE d.app_id = `+app+`
			AND d.fact <> 'null'::jsonb
			AND (`+strings.Join(accessible, " OR ")+`)
			AND (`+strings.Join(selected, " OR ")+`)
			`+excludeNormalizedCommit+`
			`+about+`
			AND d.position > `+start+`
			AND NOT EXISTS (SELECT 1 FROM github_subscription_delivery given
				WHERE given.subscription_id = `+subscription+` AND given.delivery_position = d.position)
		ORDER BY d.position LIMIT `+strconv.Itoa(DeliveryPageSize), args...)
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
		if err := rows.Scan(&delivery.Position, &delivery.Event.AppID, &delivery.Event.DeliveryID,
			&delivery.Event.RepositoryID, &event, &action, &payload); err != nil {
			return nil, err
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
	// Version and Generation are the subscription's when it was read. A subscription that moved on, by a
	// cancellation, a renewal or ingress since, is not recorded over.
	Version    int64
	Generation int64
	Matched    []Delivery
	// More says the page was full: the subscription is due again at once.
	More bool
	// Fences are the grants the match was read under, and Subject and SubjectGeneration the subject refresh.
	Fences            []githubstate.AccessFence
	Subject           githubstate.SubjectKey
	SubjectGeneration int64
	// RepairAt is the earliest expiry among access fences, checked again while recording.
	RepairAt time.Time
	// RetryAt is when pending work should resume after this page, if any.
	RetryAt *time.Time
}

// recordingCheck is what a Recording is checked against: the subscription and the grants it was read under.
type recordingCheck struct {
	// skip says the subscription was cancelled, expired or changed, so there is nothing to do for it. Otherwise
	// current says the fences and the subject refresh still hold, so the recording may be written.
	current, skip                          bool
	shadowCandidate                        sql.NullBool
	version, generation, subjectGeneration int64
}

// checkRecording runs under the GitHub lock and the subscription claim.
func (c *Coordinator) checkRecording(ctx context.Context, tx transaction.Tx, claim subscriptionstore.Claim, recording Recording) (recordingCheck, error) {
	if err := githubstate.Lock(ctx, tx); err != nil {
		return recordingCheck{}, err
	}
	if err := subscriptionstore.FenceClaimTx(ctx, tx, claim); err != nil {
		return recordingCheck{}, err
	}
	if recording.SubscriptionID != claim.SubscriptionID {
		return recordingCheck{}, fmt.Errorf("recording for subscription %s under the claim of %s", recording.SubscriptionID, claim.SubscriptionID)
	}
	var cancelled bool
	var check recordingCheck
	var expiresAt time.Time
	if err := tx.QueryRowContext(ctx, `SELECT cancelled, version, generation, expires_at, github_shadow_candidate FROM subscription WHERE id = $1 FOR UPDATE`,
		recording.SubscriptionID).Scan(&cancelled, &check.version, &check.generation, &expiresAt, &check.shadowCandidate); err != nil {
		return recordingCheck{}, fmt.Errorf("subscription %s: %w", recording.SubscriptionID, err)
	}
	if cancelled || check.version != recording.Version || !expiresAt.After(now()) {
		check.skip = true
		return check, nil
	}
	var err error
	if check.subjectGeneration, err = githubstate.SubjectGenerationTx(ctx, tx, recording.Subject); err != nil {
		return recordingCheck{}, err
	}
	check.current = len(recording.Fences) > 0 && recording.RepairAt.After(now()) &&
		check.subjectGeneration == recording.SubjectGeneration
	if check.current {
		if check.current, err = githubstate.FencesValidTx(ctx, tx, recording.Fences); err != nil {
			return recordingCheck{}, err
		}
	}
	return check, nil
}

// Record appends the matched deliveries, observations and mergeability events to the Session's mailbox, then
// moves the subscription past them and schedules its next attempt, in one transaction. Appending comes first and
// is idempotent, so a crash between the two repeats the append.
//
// Nothing is appended, and the subscription is made due at once, if a fence or the subject refresh no longer
// holds. If a grant expires while the page is written, the transaction is rolled back and the call fails with
// *githubstate.RefreshDeferredError. It fails with ErrClaimLost if the claim no longer holds, and does nothing for a
// cancelled, expired or changed subscription.
func (c *Coordinator) Record(ctx context.Context, claim subscriptionstore.Claim, recording Recording) error {
	var allowed recordingCheck
	var pending page
	if err := c.runner.RunNamed(ctx, transaction.OperationPagePreparation, func(tx transaction.Tx) error {
		var err error
		allowed, err = c.checkRecording(ctx, tx, claim, recording)
		if err != nil || !allowed.current {
			return err
		}
		pending, err = c.readPending(ctx, tx, recording)
		return err
	}); err != nil {
		return err
	}
	if allowed.current {
		entries := make([]entry, 0, len(recording.Matched)+len(pending.entries))
		for _, delivery := range recording.Matched {
			entries = append(entries, entry{key: delivery.Event.SourceEventKey(), payload: delivery.Fact})
		}
		for _, e := range append(entries, pending.entries...) {
			if err := mailbox.Append(ctx, c.mailbox, claim.SessionID, mailbox.Event{
				Provider:       "github",
				SourceEventKey: e.key,
				SubscriptionID: recording.SubscriptionID,
				Payload:        e.payload,
			}); err != nil {
				return sources.MailboxFailure(ctx, err)
			}
		}
	}
	checkpointStarted := time.Now()
	defer func() {
		transaction.RecordPhase(ctx, transaction.OperationCheckpoint, transaction.PhaseCheckpointWork, time.Since(checkpointStarted))
	}()
	checkpointed := false
	err := c.runner.RunNamed(ctx, transaction.OperationCheckpoint, func(tx transaction.Tx) error {
		check, err := c.checkRecording(ctx, tx, claim, recording)
		if err != nil || check.skip {
			return err
		}
		version, generation, subjectGeneration := check.version, check.generation, check.subjectGeneration
		if !check.current || !allowed.current {
			due := now()
			if err := c.subscriptions.ScheduleSourceTx(ctx, tx, recording.SubscriptionID, &due); err != nil {
				return err
			}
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
		next := recording.RetryAt
		drained := !recording.More && !pending.more && generation == recording.Generation
		if !drained {
			due := now()
			next = &due
		}
		if err := c.subscriptions.SourceSucceededTx(ctx, tx, recording.SubscriptionID, next, now(), drained); err != nil {
			return err
		}
		// Recheck every time-sensitive fence after appending and scheduling so expiry rolls the whole page back.
		if err := subscriptionstore.FenceClaimTx(ctx, tx, claim); err != nil {
			return err
		}
		var finalCancelled bool
		var finalVersion, finalGeneration int64
		var finalExpiresAt time.Time
		if err := tx.QueryRowContext(ctx, `SELECT cancelled, version, generation, expires_at FROM subscription WHERE id = $1`,
			recording.SubscriptionID).Scan(&finalCancelled, &finalVersion, &finalGeneration, &finalExpiresAt); err != nil {
			return err
		}
		if finalCancelled || finalVersion != version || !finalExpiresAt.After(now()) {
			return &githubstate.RefreshDeferredError{Until: now()}
		}
		finalSubjectGeneration, err := githubstate.SubjectGenerationTx(ctx, tx, recording.Subject)
		if err != nil {
			return err
		}
		if finalGeneration != generation || finalSubjectGeneration != subjectGeneration {
			return &githubstate.RefreshDeferredError{Until: now()}
		}
		valid, err := githubstate.FencesValidTx(ctx, tx, recording.Fences)
		if err != nil {
			return err
		}
		if !valid || !recording.RepairAt.After(now()) {
			return &githubstate.RefreshDeferredError{Until: now()}
		}
		checkpointed = true
		return postgres.Notify(ctx, tx, wakeup.WorkChannel, "")
	})
	if err == nil && checkpointed && c.publication.Mode == "shadow" && allowed.shadowCandidate.Valid {
		matched := len(recording.Matched) + len(pending.entries)
		c.publication.ObservePage(ctx, allowed.shadowCandidate.Bool, matched > 0)
		if matched > 0 && !allowed.shadowCandidate.Bool {
			slog.WarnContext(ctx, "GitHub shadow routing missed a nonempty page", "subscription_id", recording.SubscriptionID,
				"generation", recording.Generation, "raw", len(recording.Matched), "generated", len(pending.entries))
		}
	}
	return err
}

// readPending reads what the subscription is owed besides its webhook deliveries: current-state snapshots and
// transitions of commit and pull request state, and mergeability changes. It writes nothing.
func (c *Coordinator) readPending(ctx context.Context, tx transaction.Tx, recording Recording) (page, error) {
	var pending page
	for _, read := range []func() (page, error){
		func() (page, error) {
			return c.readBranchHead(ctx, tx, recording.SubscriptionID, recording.Subject, recording.Fences)
		},
		func() (page, error) {
			return c.readMergeability(ctx, tx, recording.SubscriptionID, recording.Subject, recording.Fences)
		},
		func() (page, error) {
			return c.readCommitObservations(ctx, tx, recording.SubscriptionID, recording.Subject, recording.Fences)
		},
		func() (page, error) {
			return c.readPRState(ctx, tx, recording.SubscriptionID, recording.Subject, recording.Fences)
		},
	} {
		next, err := read()
		if err != nil {
			return page{}, err
		}
		pending.add(next)
	}
	return pending, nil
}
