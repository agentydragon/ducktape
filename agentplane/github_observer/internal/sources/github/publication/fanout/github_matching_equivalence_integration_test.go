package fanout

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"testing"

	githubfilters "github.com/agentydragon/ducktape/agentplane/github_observer/internal/sources/github/filters"
	"github.com/agentydragon/ducktape/agentplane/github_observer/internal/sources/github/observation"
	githubstate "github.com/agentydragon/ducktape/agentplane/github_observer/internal/sources/github/state"
	"github.com/agentydragon/ducktape/agentplane/github_observer/internal/sources/github/state/statetest"
	"github.com/agentydragon/ducktape/agentplane/github_observer/internal/transaction"
	"github.com/agentydragon/ducktape/agentplane/subscriptions/github/model"
	"github.com/agentydragon/ducktape/agentplane/testing/postgres"
)

// deliveryFirstPage is the previous delivery-first query, kept as an integration oracle for the
// subject-first matcher. Compare complete Delivery values so position order, IDs and compact facts
// all stay the same.
func deliveryFirstPage(ctx context.Context, c *Coordinator, match Match) ([]Delivery, error) {
	var args githubfilters.Args
	access := match.Fence.Key
	selected := make([]string, len(match.Filters))
	for i, filter := range match.Filters {
		selected[i] = "(d.event = " + args.Add(string(filter.Event))
		if filter.Actions != nil {
			actions := make([]string, len(filter.Actions))
			for j, action := range filter.Actions {
				actions[j] = args.Add(action)
			}
			selected[i] += " AND d.action IN (" + strings.Join(actions, ", ") + ")"
		}
		if match.Subject.Kind == "pull_request" {
			switch filter.Event {
			case model.EventPullRequestReview:
				selected[i] += " AND NOT d.pr_normalized"
			case model.EventPullRequest:
				if filter.Actions == nil {
					selected[i] += " AND NOT d.pr_normalized"
				} else {
					selected[i] += " AND NOT (d.pr_normalized AND d.action = d.pr_normalized_action)"
				}
			}
		}
		selected[i] += ")"
	}
	ciEvents := model.CIEvents()
	ci := make([]string, len(ciEvents))
	for i, event := range ciEvents {
		ci[i] = args.Add(string(event))
	}
	repository, kind, key := args.Add(match.Subject.RepositoryID), args.Add(match.Subject.Kind), args.Add(match.Subject.Key)
	about := "(d.event IN (" + strings.Join(ci, ", ") + `) AND EXISTS (
		SELECT 1 FROM github_subject_revision r
		WHERE r.repository_id = ` + repository + ` AND r.kind = ` + kind + ` AND r.subject_key = ` + key + `
			AND r.sha = d.head_sha))`
	if match.Subject.Kind != "commit" {
		about = `EXISTS (
		SELECT 1 FROM github_delivery_subject ds
		WHERE ds.delivery_position = d.position AND ds.repository_id = ` + repository + ` AND ds.kind = ` + kind + `
			AND ds.subject_key = ` + key + `) OR ` + about
	}
	subscription := args.Add(match.SubscriptionID)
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
	rows, err := c.db.QueryContext(ctx, `
		SELECT d.position, d.app_id, d.delivery_id, d.repository_id, d.event, d.action, d.fact_json, d.received_at,
			CASE WHEN `+providerUpdatedAt+` BETWEEN d.received_at - interval '1 day' AND d.received_at
				THEN `+providerUpdatedAt+` END
		FROM github_delivery d
		WHERE d.app_id = `+args.Add(access.AppID)+`
			AND json_typeof(d.fact_json) <> 'null'
			AND d.repository_id = `+args.Add(access.RepositoryID)+` AND d.installation_id = `+args.Add(access.InstallationID)+`
			AND (`+strings.Join(selected, " OR ")+`)
			AND (`+about+`)
			`+excludeNormalizedCommit+`
			AND d.position > (SELECT github_start_position FROM subscription WHERE id = `+subscription+`)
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
		var fact []byte
		var providerUpdated sql.NullTime
		if err := rows.Scan(&delivery.Position, &delivery.Event.AppID, &delivery.Event.DeliveryID,
			&delivery.Event.RepositoryID, &event, &action, &fact, &delivery.ReceivedAt, &providerUpdated); err != nil {
			return nil, err
		}
		if providerUpdated.Valid {
			delivery.ProviderUpdatedAt = &providerUpdated.Time
		}
		delivery.Event.Event = model.EventName(event)
		if action.Valid {
			delivery.Event.Action = &action.String
		}
		delivery.Fact = fact
		deliveries = append(deliveries, delivery)
	}
	return deliveries, rows.Err()
}

func insertMatchingNoise(t *testing.T, g githubFixture, count int) {
	t.Helper()
	err := g.runner.Run(t.Context(), func(tx transaction.Tx) error {
		for range count {
			noise := g.delivery("check_run", withAction("completed"), atCommit(commitC), labelled("unrelated commit"))
			created, err := githubstate.ReceiveTx(t.Context(), tx, noise)
			if err != nil {
				return err
			}
			if !created {
				return errors.New("unrelated test delivery was already stored")
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	// The oracle compares published rows. Apply unrelated work in a single test transaction.
	err = g.runner.Run(t.Context(), func(tx transaction.Tx) error {
		for range count {
			receipt, err := githubstate.ApplyNextTx(t.Context(), tx)
			if err != nil {
				return err
			}
			if receipt == nil {
				return errors.New("unrelated test delivery was missing from the queue")
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestSubjectFirstDeliveryPagesMatchDeliveryFirstQuery(t *testing.T) {
	g := newGitHubFixture(t)
	// This direct receipt predates subscription creation and must stay outside every page.
	g.deliver(t, "issue_comment", withAction("created"), onPullRequest(7), labelled("before follow"))

	const secondInstallation = 22
	secondBaseGrant := statetest.Grant(t, g.state, g.app, secondInstallation, observation.Repository{ID: g.repository, Name: testRepositoryName})
	fork := g.fork(1000)
	const forkInstallation = 23
	forkGrant := statetest.Grant(t, g.state, g.app, forkInstallation, fork)
	subject := model.PullRequestSubject{Number: 7}
	source := g.source(subject,
		model.EventFilter{Event: model.EventIssueComment, Actions: []string{"created"}},
		model.EventFilter{Event: model.EventPullRequest, Actions: []string{"opened", "synchronize"}},
		model.EventFilter{Event: model.EventCheckRun, Actions: []string{"completed"}},
	)
	sub := g.follow(t, source)
	g.addRevision(t, sub.Subject, commitA)

	statetest.Validate(t, g.state, secondBaseGrant)
	statetest.Validate(t, g.state, forkGrant)

	match := Match{
		SubscriptionID: sub.ID,
		Subject:        sub.Subject,
		Filters:        sub.Source.Filters(),
		Observations:   sub.Source.CommitObservationSelection(),
		Fence:          statetest.Validate(t, g.state, g.access()),
	}

	// A growing population of receipts unrelated to the subject exercises the query at scale without a
	// timing assertion. The result must remain the same as the delivery-first query.
	insertMatchingNoise(t, g, 512)
	for i := range DeliveryPageSize + 2 {
		g.deliver(t, "issue_comment", withAction("created"), onPullRequest(7), labelled(fmt.Sprintf("comment %03d", i)))
	}
	secondGrantComment := g.deliver(t, "issue_comment", withAction("created"), onPullRequest(7),
		inInstallation(secondInstallation), labelled("second installation"))
	overlap := g.deliver(t, "check_run", withAction("completed"), onPullRequest(7), atCommit(commitA), labelled("direct and revision"))
	forkCheck := g.deliver(t, "check_run", withAction("completed"),
		inRepository(fork.ID, fork.Name), inInstallation(forkInstallation), atCommit(commitB), labelled("fork check"))
	g.deliver(t, "check_run", withAction("completed"),
		inRepository(fork.ID, fork.Name), inInstallation(forkInstallation+1), atCommit(commitB), labelled("ungranted fork check"))
	g.deliver(t, "check_run", withAction("created"), atCommit(commitA), labelled("wrong check action"))
	g.deliver(t, "issue_comment", withAction("edited"), onPullRequest(7), labelled("wrong comment action"))
	g.deliver(t, "pull_request", withAction("closed"), onPullRequest(7), labelled("wrong PR action"))
	rawSynchronize := g.deliver(t, "pull_request", withAction("synchronize"), onPullRequest(7), atCommit(commitA), labelled("raw synchronize"))
	rawOpened := g.deliver(t, "pull_request", withAction("opened"), onPullRequest(7), labelled("raw opened"))
	normalizedOpened := g.deliver(t, "pull_request", withAction("opened"), onPullRequest(7), labelled("normalized opened"))
	postgres.Exec(t, g.db, `UPDATE github_delivery SET pr_normalized = true, pr_normalized_action = 'opened' WHERE app_id = $1 AND delivery_id = $2`,
		g.app, normalizedOpened.DeliveryID)
	nullFact := g.deliver(t, "issue_comment", withAction("created"), onPullRequest(7), labelled("legacy null fact"))
	postgres.Exec(t, g.db, `UPDATE github_delivery SET fact_json = 'null', fact_proto = NULL WHERE app_id = $1 AND delivery_id = $2`, g.app, nullFact.DeliveryID)

	_, overlapPosition := g.storedDelivery(t, g.app, overlap.DeliveryID)
	_, forkPosition := g.storedDelivery(t, g.app, forkCheck.DeliveryID)
	_, secondGrantPosition := g.storedDelivery(t, g.app, secondGrantComment.DeliveryID)
	_, rawPosition := g.storedDelivery(t, g.app, rawSynchronize.DeliveryID)
	_, rawOpenedPosition := g.storedDelivery(t, g.app, rawOpened.DeliveryID)
	all := make([]Delivery, 0, DeliveryPageSize+8)
	pageSizes := make([]int, 0, 2)
	for {
		want, err := deliveryFirstPage(t.Context(), g.coordinator, match)
		if err != nil {
			t.Fatal(err)
		}
		got, err := g.coordinator.Deliveries(t.Context(), match)
		if err != nil {
			t.Fatal(err)
		}
		requireEqual(t, got, want)
		if len(got) == 0 {
			break
		}
		pageSizes = append(pageSizes, len(got))
		all = append(all, got...)
		for _, delivery := range got {
			if delivery.Position == forkPosition || delivery.Position == secondGrantPosition {
				t.Fatalf("matched receipt %d outside the bound repository or installation", delivery.Position)
			}
			postgres.Exec(t, g.db, `INSERT INTO github_subscription_delivery (subscription_id, delivery_position) VALUES ($1, $2)`,
				sub.ID, delivery.Position)
		}
	}
	if len(all) != DeliveryPageSize+5 {
		t.Fatalf("matched %d deliveries, want %d", len(all), DeliveryPageSize+5)
	}
	requireEqual(t, pageSizes, []int{DeliveryPageSize, 5})
	for _, position := range []int64{overlapPosition, rawPosition, rawOpenedPosition} {
		count := 0
		for _, delivery := range all {
			if delivery.Position == position {
				count++
			}
		}
		if count != 1 {
			t.Errorf("delivery position %d appeared %d times, want once", position, count)
		}
	}
}

func TestSubjectFirstDeliveryPagesPreserveCommitObservationSuppression(t *testing.T) {
	g := newGitHubFixture(t)
	sub := g.follow(t, g.source(model.PullRequestSubject{Number: 7}))
	g.addRevision(t, sub.Subject, commitA)
	rawCheck := g.deliver(t, "check_run", withAction("completed"), atCommit(commitA), labelled("raw check"))
	generatedCheck := g.deliver(t, "check_run", withAction("completed"), atCommit(commitA), labelled("generated check"))
	postgres.Exec(t, g.db, `UPDATE github_delivery SET commit_normalized = true WHERE app_id = $1 AND delivery_id = $2`,
		g.app, generatedCheck.DeliveryID)
	rawStatus := g.deliver(t, "status", atCommit(commitA), labelled("raw status"))
	generatedStatus := g.deliver(t, "status", atCommit(commitA), labelled("generated status"))
	postgres.Exec(t, g.db, `UPDATE github_delivery SET commit_normalized = true WHERE app_id = $1 AND delivery_id = $2`,
		g.app, generatedStatus.DeliveryID)

	match := Match{
		SubscriptionID: sub.ID,
		Subject:        sub.Subject,
		Filters:        sub.Source.Filters(),
		Observations:   sub.Source.CommitObservationSelection(),
		Fence:          statetest.Validate(t, g.state, g.access()),
	}
	want, err := deliveryFirstPage(t.Context(), g.coordinator, match)
	if err != nil {
		t.Fatal(err)
	}
	got, err := g.coordinator.Deliveries(t.Context(), match)
	if err != nil {
		t.Fatal(err)
	}
	requireEqual(t, got, want)
	if len(got) != 2 {
		t.Fatalf("matched %d deliveries, want two raw observations", len(got))
	}
	for _, delivery := range got {
		if delivery.Event.DeliveryID != rawCheck.DeliveryID && delivery.Event.DeliveryID != rawStatus.DeliveryID {
			t.Errorf("matched normalized delivery %s", delivery.Event.DeliveryID)
		}
	}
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
