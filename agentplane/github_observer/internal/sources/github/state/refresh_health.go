package state

import (
	"context"
	"fmt"
	"time"

	"github.com/agentydragon/ducktape/agentplane/github_observer/internal/sqlcdb"

	githubmodel "github.com/agentydragon/ducktape/agentplane/notifications/github/model" // Distinguishes GitHub-owned types from common notification model types.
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
	selected func(uuid.UUID, []byte) (map[githubmodel.EventName]bool, error),
) (map[string]RefreshHealth, error) {
	rows, err := sqlcdb.New(g.db).RefreshHealth(ctx, appID)
	if err != nil {
		return nil, fmt.Errorf("query GitHub PR refresh snapshot: %w", err)
	}

	seen := make(map[RefreshKey]bool)
	sample := make(map[string]RefreshHealth)
	for _, v := range rows {
		at, id, creation := v.SampledAt, v.ID, v.CreationProto
		access := AccessKey{AppID: appID, InstallationID: v.InstallationID.Int64, RepositoryID: v.RepositoryID.Int64}
		subject := SubjectKey{Kind: "pull_request", Key: v.SubjectKey.String}
		grant := refreshRow{lastSuccessAt: v.GrantLastSuccessAt, errorMessage: v.GrantError, nextAttempt: v.GrantNextAttempt, claimUntil: v.GrantClaimUntil}
		pr := refreshRow{lastSuccessAt: v.PrLastSuccessAt, errorMessage: v.PrError, nextAttempt: v.PrNextAttempt, claimUntil: v.PrClaimUntil}
		checks := refreshRow{lastSuccessAt: v.ChecksLastSuccessAt, errorMessage: v.ChecksError, nextAttempt: v.ChecksNextAttempt, claimUntil: v.ChecksClaimUntil}
		statuses := refreshRow{lastSuccessAt: v.StatusesLastSuccessAt, errorMessage: v.StatusesError, nextAttempt: v.StatusesNextAttempt, claimUntil: v.StatusesClaimUntil}
		reviews := refreshRow{lastSuccessAt: v.ReviewsLastSuccessAt, errorMessage: v.ReviewsError, nextAttempt: v.ReviewsNextAttempt, claimUntil: v.ReviewsClaimUntil}
		conversation := refreshRow{lastSuccessAt: v.ConversationLastSuccessAt, errorMessage: v.ConversationError, nextAttempt: v.ConversationNextAttempt, claimUntil: v.ConversationClaimUntil}
		inline := refreshRow{lastSuccessAt: v.InlineLastSuccessAt, errorMessage: v.InlineError, nextAttempt: v.InlineNextAttempt, claimUntil: v.InlineClaimUntil}
		grant.validUntil, grant.validatedInstallationGeneration, grant.installationGeneration = v.ValidUntil, v.ValidatedInstallationGeneration, v.Generation
		events, err := selected(id, creation)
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
	return sample, nil
}
