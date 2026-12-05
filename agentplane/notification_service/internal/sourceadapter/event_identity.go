package sourceadapter

import (
	githubmodel "github.com/agentydragon/ducktape/agentplane/notification_service/internal/sources/github/model" // Distinguishes GitHub-owned types from common notification model types.
)

// EventIdentity is the closed set of source event identities accepted by mailbox appends.
type EventIdentity interface{ isEventIdentity() }

type (
	GitHubEvent            struct{ githubmodel.WebhookEvent }
	GitHubObservationEvent struct {
		githubmodel.ObservationEvent
	}
	GitHubMergeabilityEvent struct {
		githubmodel.MergeabilityEvent
	}
	GitHubMergeabilitySnapshotEvent struct {
		githubmodel.MergeabilitySnapshotEvent
	}
)

func (GitHubEvent) isEventIdentity()                     {}
func (GitHubObservationEvent) isEventIdentity()          {}
func (GitHubMergeabilityEvent) isEventIdentity()         {}
func (GitHubMergeabilitySnapshotEvent) isEventIdentity() {}

func WrapGitHubObservationEvent(value githubmodel.ObservationEvent) GitHubObservationEvent {
	return GitHubObservationEvent{value}
}

func WrapGitHubMergeabilityEvent(value githubmodel.MergeabilityEvent) GitHubMergeabilityEvent {
	return GitHubMergeabilityEvent{value}
}

func WrapGitHubMergeabilitySnapshotEvent(value githubmodel.MergeabilitySnapshotEvent) GitHubMergeabilitySnapshotEvent {
	return GitHubMergeabilitySnapshotEvent{value}
}
