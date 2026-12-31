package fanout

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/agentydragon/ducktape/agentplane/github_observer/internal/sources/github/storagecodec"

	"github.com/agentydragon/ducktape/agentplane/github_observer/internal/sqlcdb"

	"github.com/agentydragon/ducktape/agentplane/github_observer/internal/sources"
	githubfilters "github.com/agentydragon/ducktape/agentplane/github_observer/internal/sources/github/filters"
	githubmodel "github.com/agentydragon/ducktape/agentplane/subscriptions/github/model" // Distinguishes GitHub-owned types from common subscription model types.

	"github.com/agentydragon/ducktape/agentplane/github_observer/internal/sources/github/publication"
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
const DeliveryPageSize = 128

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
	selection := githubfilters.Select(match.Filters, false)
	comments, normalized := []string{}, []string{}
	for _, e := range githubmodel.SelectedCommentEvents(match.Filters) {
		comments = append(comments, string(e))
	}
	if match.Observations.CheckRuns {
		normalized = append(normalized, string(githubmodel.EventCheckRun))
	}
	if match.Observations.CommitStatuses {
		normalized = append(normalized, string(githubmodel.EventStatus))
	}
	rows, err := sqlcdb.New(c.db).Deliveries(ctx, sqlcdb.DeliveriesParams{
		Repo: &match.Subject.RepositoryID, Kind: match.Subject.Kind, Subject: match.Subject.Key, Watch: match.SubscriptionID, App: match.Fence.Key.AppID, Installation: match.Fence.Key.InstallationID, PageSize: DeliveryPageSize,
		Events: selection.Events, ActionEvents: selection.ActionEvents, Actions: selection.Actions, Comments: comments, Normalized: normalized, CiEvents: githubmodel.SelectedCIEvents(match.Filters),
	})
	if err != nil {
		return nil, err
	}
	var deliveries []Delivery
	for _, r := range rows {
		var delivery Delivery
		delivery.Position, delivery.Event.AppID, delivery.Event.DeliveryID, delivery.Event.RepositoryID, delivery.ReceivedAt = r.Position, r.AppID, r.DeliveryID, *r.RepositoryID, r.ReceivedAt

		if r.HasProviderTime {
			delivery.ProviderUpdatedAt = &r.ProviderTime
		}
		delivery.Event.Event = githubmodel.EventName(r.Event)
		delivery.Event.Action = r.Action
		delivery.Fact, err = storagecodec.ReadFact(r.FactProto, r.FactJson)
		if err != nil {
			return nil, err
		}
		deliveries = append(deliveries, delivery)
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
			entries = append(entries, entry{
				key: delivery.Event.SourceEventKey(), payload: delivery.Fact,
				batchable: routineWebhook(delivery.Event.Event, delivery.Fact),
			})
		}
		for i, e := range append(entries, pending.entries...) {
			if err := mailbox.Append(ctx, c.mailbox, mailbox.Event{
				Provider:       "github",
				SourceEventKey: e.key,
				SubscriptionID: recording.SubscriptionID,
				Payload:        e.payload, Batchable: e.batchable,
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
			if err := tx.Queries.RecordDelivery(ctx, recording.SubscriptionID, int64(delivery.Position)); err != nil {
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
	if err == nil && checkpointed && allowed.shadowCandidate.Valid {
		matched := len(recording.Matched) + len(pending.entries)
		publication.ObservePage(ctx, allowed.shadowCandidate.Bool, matched > 0)
		if matched > 0 && !allowed.shadowCandidate.Bool {
			slog.WarnContext(ctx, "GitHub shadow routing missed a nonempty page", "subscription_id", recording.SubscriptionID,
				"generation", recording.Generation, "raw", len(recording.Matched), "generated", len(pending.entries))
		}
	}
	return err
}
