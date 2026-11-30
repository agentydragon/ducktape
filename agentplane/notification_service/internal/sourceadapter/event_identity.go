package sourceadapter

import (
	githubmodel "github.com/agentydragon/ducktape/agentplane/notification_service/internal/sources/github/model" // Distinguishes GitHub-owned types from common notification model types.
	"github.com/agentydragon/ducktape/agentplane/notification_service/model"
)

// EventIdentity is the closed set of source event identities accepted by mailbox appends.
type EventIdentity interface{ isEventIdentity() }

type (
	ActionsEvent           struct{ model.ActionsEvent }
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
	MessageEvent struct{ model.MessageEvent }
)

func (ActionsEvent) isEventIdentity()                    {}
func (GitHubEvent) isEventIdentity()                     {}
func (GitHubObservationEvent) isEventIdentity()          {}
func (GitHubMergeabilityEvent) isEventIdentity()         {}
func (GitHubMergeabilitySnapshotEvent) isEventIdentity() {}
func (MessageEvent) isEventIdentity()                    {}

func WrapActionsEvent(value model.ActionsEvent) ActionsEvent     { return ActionsEvent{value} }
func WrapGitHubEvent(value githubmodel.WebhookEvent) GitHubEvent { return GitHubEvent{value} }
func WrapGitHubObservationEvent(value githubmodel.ObservationEvent) GitHubObservationEvent {
	return GitHubObservationEvent{value}
}

func WrapGitHubMergeabilityEvent(value githubmodel.MergeabilityEvent) GitHubMergeabilityEvent {
	return GitHubMergeabilityEvent{value}
}

func WrapGitHubMergeabilitySnapshotEvent(value githubmodel.MergeabilitySnapshotEvent) GitHubMergeabilitySnapshotEvent {
	return GitHubMergeabilitySnapshotEvent{value}
}
func WrapMessageEvent(value model.MessageEvent) MessageEvent { return MessageEvent{value} }
