package state

import (
	"context"
	"fmt"
	"time"

	githubmodel "github.com/agentydragon/ducktape/agentplane/notification_service/internal/sources/github/model" // Distinguishes GitHub-owned types from common notification model types.
	"github.com/google/uuid"
)

// RefreshHealth counts distinct shared refreshes selected by active PR followers.
type RefreshHealth struct {
	Outstanding, WithoutSuccess int64
	OldestSuccessAge            *time.Duration
}

// PRRefreshHealth reads one database snapshot, without acquiring a refresh
// lease or the ingress lock. The caller decodes the subscription and applies
// the same event selection as reconciliation.
func (g *State) PRRefreshHealth(ctx context.Context, appID int64,
	selected func(uuid.UUID, []byte, string) (map[githubmodel.EventName]bool, error),
) (map[string]RefreshHealth, error) {
	rows, err := g.db.QueryContext(ctx, prRefreshSnapshot, appID)
	if err != nil {
		return nil, fmt.Errorf("query GitHub PR refresh snapshot: %w", err)
	}
	defer rows.Close()
	seen := make(map[RefreshKey]bool)
	sample := make(map[string]RefreshHealth)
	for rows.Next() {
		var at time.Time
		var id uuid.UUID
		var creation []byte
		var idempotencyKey string
		access := AccessKey{AppID: appID}
		subject := SubjectKey{Kind: "pull_request"}
		var grant, pr, checks, statuses, reviews, conversation, inline refreshRow
		dest := []any{
			&at, &id, &creation, &idempotencyKey, &access.InstallationID, &access.RepositoryID, &subject.Key,
			&grant.validUntil, &grant.validatedInstallationGeneration, &grant.installationGeneration,
		}
		for _, row := range []*refreshRow{&grant, &pr, &checks, &statuses, &reviews, &conversation, &inline} {
			dest = append(dest, &row.lastSuccessAt, &row.errorMessage, &row.nextAttempt, &row.claimUntil)
		}
		if err := rows.Scan(dest...); err != nil {
			return nil, fmt.Errorf("scan GitHub PR refresh snapshot: %w", err)
		}
		events, err := selected(id, creation, idempotencyKey)
		if err != nil {
			return nil, err
		}
		record := func(key RefreshKey, row refreshRow) {
			if seen[key] {
				return
			}
			seen[key] = true
			resource := key.ResourceName()
			health := sample[resource]
			if !g.refreshFresh(key, row, at) || (row.claimUntil.Valid && row.claimUntil.Time.After(at)) {
				health.Outstanding++
			}
			if !row.lastSuccessAt.Valid {
				health.WithoutSuccess++
			} else if age := max(0, at.Sub(row.lastSuccessAt.Time)); health.OldestSuccessAge == nil || age > *health.OldestSuccessAge {
				health.OldestSuccessAge = &age
			}
			sample[resource] = health
		}

		subject.RepositoryID = access.RepositoryID
		record(access, grant)
		record(subject, pr)
		feedback := ReviewRefreshKey{AppID: appID, InstallationID: access.InstallationID, Subject: subject}
		if events[githubmodel.EventCheckRun] {
			record(CommitRefreshKey{AppID: appID, InstallationID: access.InstallationID, Subject: subject, Event: githubmodel.EventCheckRun}, checks)
		}
		if events[githubmodel.EventStatus] {
			record(CommitRefreshKey{AppID: appID, InstallationID: access.InstallationID, Subject: subject, Event: githubmodel.EventStatus}, statuses)
		}
		if events[githubmodel.EventPullRequestReview] {
			record(feedback, reviews)
		}
		if events[githubmodel.EventIssueComment] {
			record(CommentRefreshKey{ReviewRefreshKey: feedback, Event: githubmodel.EventIssueComment}, conversation)
		}
		if events[githubmodel.EventPullRequestReviewComment] {
			record(CommentRefreshKey{ReviewRefreshKey: feedback, Event: githubmodel.EventPullRequestReviewComment}, inline)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read GitHub PR refresh snapshot: %w", err)
	}
	return sample, nil
}

// One row per subscription. Every join includes the shared row's full key.
// Missing optional rows must survive the join to count as awaiting first success.
const prRefreshSnapshot = `
SELECT statement_timestamp(), s.id, s.creation_proto, s.idempotency_key, s.installation_id, s.repository_id, s.subject_key,
    a.valid_until, a.validated_installation_generation, i.generation,
    a.last_success_at, a.error, a.next_attempt, a.claim_until,
    p.last_success_at, p.error, p.next_attempt, p.claim_until,
    c.last_success_at, c.error, c.next_attempt, c.claim_until,
    t.last_success_at, t.error, t.next_attempt, t.claim_until,
    r.last_success_at, r.error, r.next_attempt, r.claim_until,
    m.last_success_at, m.error, m.next_attempt, m.claim_until,
    l.last_success_at, l.error, l.next_attempt, l.claim_until
FROM (
    SELECT id, creation_proto, idempotency_key, github_app_id AS app_id, github_installation_id AS installation_id,
        github_repository_id AS repository_id, github_subject_kind AS subject_kind, github_subject_key AS subject_key
    FROM subscription
    WHERE source_provider = 'github' AND github_subject_kind = 'pull_request' AND github_app_id = $1
        AND NOT cancelled AND expires_at > statement_timestamp()
) s
JOIN github_installation i USING (app_id, installation_id)
LEFT JOIN github_repository_access a USING (app_id, installation_id, repository_id)
LEFT JOIN (SELECT * FROM github_commit_refresh WHERE event = 'check_run') c
    USING (app_id, installation_id, repository_id, subject_kind, subject_key)
LEFT JOIN (SELECT * FROM github_commit_refresh WHERE event = 'status') t
    USING (app_id, installation_id, repository_id, subject_kind, subject_key)
LEFT JOIN github_review_refresh r USING (app_id, installation_id, repository_id, subject_kind, subject_key)
LEFT JOIN (SELECT * FROM github_comment_refresh WHERE event = 'issue_comment') m
    USING (app_id, installation_id, repository_id, subject_kind, subject_key)
LEFT JOIN (SELECT * FROM github_comment_refresh WHERE event = 'pull_request_review_comment') l
    USING (app_id, installation_id, repository_id, subject_kind, subject_key)
LEFT JOIN github_subject p ON p.repository_id = s.repository_id AND p.kind = s.subject_kind AND p.subject_key = s.subject_key`
