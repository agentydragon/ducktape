package state

import (
	"context"
	"fmt"
	"time"

	githubmodel "github.com/agentydragon/ducktape/agentplane/subscriptions/github/model" // Distinguishes GitHub-owned types from common subscription model types.
	"github.com/google/uuid"
)

// RefreshHealth counts distinct shared refreshes selected by active PR followers.
type RefreshHealth struct {
	Outstanding, WithoutSuccess int64
	OldestSuccessAge            *time.Duration
}

type PRHealth struct {
	Resources     map[string]RefreshHealth
	PendingPairs  int64
	OldestPending time.Duration
}

// PRRefreshHealth reads one database snapshot, without acquiring a refresh
// lease or the ingress lock. The caller decodes the subscription and applies
// the same event selection as reconciliation.
func (g *State) PRRefreshHealth(ctx context.Context, appID int64,
	selected func(uuid.UUID, []byte) (map[githubmodel.EventName]bool, error),
) (PRHealth, error) {
	rows, err := g.queries.RefreshHealth(ctx, appID)
	if err != nil {
		return PRHealth{}, fmt.Errorf("query GitHub PR refresh snapshot: %w", err)
	}

	seen := make(map[RefreshKey]bool)
	sample := PRHealth{Resources: make(map[string]RefreshHealth)}
	for _, v := range rows {
		at, id, creation := v.SampledAt, v.ID, v.CreationProto
		access := AccessKey{AppID: appID, InstallationID: v.InstallationID.Int64, RepositoryID: v.RepositoryID.Int64}
		subject := SubjectKey{Kind: "pull_request", Key: v.SubjectKey.String}
		grant := refreshRow{LastSuccessAt: v.GrantLastSuccessAt, Error: v.GrantError, NextAttempt: v.GrantNextAttempt, ClaimUntil: v.GrantClaimUntil}
		pr := refreshRow{LastSuccessAt: v.PrLastSuccessAt, Error: v.PrError, NextAttempt: v.PrNextAttempt, ClaimUntil: v.PrClaimUntil}
		checks := refreshRow{LastSuccessAt: v.ChecksLastSuccessAt, Error: v.ChecksError, NextAttempt: v.ChecksNextAttempt, ClaimUntil: v.ChecksClaimUntil}
		statuses := refreshRow{LastSuccessAt: v.StatusesLastSuccessAt, Error: v.StatusesError, NextAttempt: v.StatusesNextAttempt, ClaimUntil: v.StatusesClaimUntil}
		reviews := refreshRow{LastSuccessAt: v.ReviewsLastSuccessAt, Error: v.ReviewsError, NextAttempt: v.ReviewsNextAttempt, ClaimUntil: v.ReviewsClaimUntil}
		conversation := refreshRow{LastSuccessAt: v.ConversationLastSuccessAt, Error: v.ConversationError, NextAttempt: v.ConversationNextAttempt, ClaimUntil: v.ConversationClaimUntil}
		inline := refreshRow{LastSuccessAt: v.InlineLastSuccessAt, Error: v.InlineError, NextAttempt: v.InlineNextAttempt, ClaimUntil: v.InlineClaimUntil}
		grant.ValidUntil, grant.ValidatedInstallationGeneration, grant.InstallationGeneration = v.ValidUntil, v.ValidatedInstallationGeneration, v.Generation
		events, err := selected(id, creation)
		if err != nil {
			return PRHealth{}, err
		}
		record := func(key RefreshKey, row refreshRow) {
			if seen[key] {
				return
			}
			seen[key] = true
			resource := key.ResourceName()
			health := sample.Resources[resource]
			if !g.refreshFresh(key, row, at) || (row.ClaimUntil.Valid && row.ClaimUntil.Time.After(at)) {
				health.Outstanding++
			}
			if !row.LastSuccessAt.Valid {
				health.WithoutSuccess++
			} else if age := max(0, at.Sub(row.LastSuccessAt.Time)); health.OldestSuccessAge == nil || age > *health.OldestSuccessAge {
				health.OldestSuccessAge = &age
			}
			sample.Resources[resource] = health
		}

		subject.RepositoryID = access.RepositoryID
		record(access, grant)
		if !seen[subject] && v.MergeabilityPendingSince.Valid {
			sample.PendingPairs++
			sample.OldestPending = max(sample.OldestPending, at.Sub(v.MergeabilityPendingSince.Time))
		}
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
