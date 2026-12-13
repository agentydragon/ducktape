package model

import "database/sql"

// SubscriptionBinding holds the existing source-binding columns of a subscription row.
type SubscriptionBinding struct {
	ActionsAfterSequence sql.NullInt64
	GitHubStartPosition  sql.NullInt64
	// The three event logs have independent, non-null boundaries. Actions use zero.
	GitHubCommitAfterSequence                       int64
	GitHubPRStateAfterSequence                      int64
	GitHubMergeabilityAfterSequence                 int64
	GitHubApp, GitHubInstallation, GitHubRepository sql.NullInt64
	GitHubSubjectKind, GitHubSubjectKey             sql.NullString
}
