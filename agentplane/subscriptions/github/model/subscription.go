package model

import (
	"cmp"
	"slices"
	"strconv"

	"github.com/agentydragon/ducktape/agentplane/subscriptions/model"
)

// Source follows one GitHub subject.
type Source struct {
	Repository string
	Subject    Subject
	// Events are the filters as a set: nil selects the subject's defaults, and order and repeats are not part of
	// the subscription's identity.
	Events []EventFilter
}

// Subject is what a GitHub subscription follows.
type Subject interface{ isSubject() }

type (
	PullRequestSubject struct {
		Number         int64
		PollAfterMerge bool
	}
	IssueSubject  struct{ Number int64 }
	BranchSubject struct{ Name string }
	CommitSubject struct{ SHA string }
)

func (PullRequestSubject) isSubject() {}
func (IssueSubject) isSubject()       {}
func (BranchSubject) isSubject()      {}
func (CommitSubject) isSubject()      {}

// SubjectIdentity validates a subject and returns its kind and key within a repository.
func SubjectIdentity(subject Subject) (kind, key string, err error) {
	switch subject := subject.(type) {
	case PullRequestSubject:
		if subject.Number <= 0 {
			return "", "", model.Invalid("pull request number must be positive")
		}
		return "pull_request", strconv.FormatInt(subject.Number, 10), nil
	case IssueSubject:
		if subject.Number <= 0 {
			return "", "", model.Invalid("issue number must be positive")
		}
		return "issue", strconv.FormatInt(subject.Number, 10), nil
	case BranchSubject:
		if err := model.CheckText("branch name", subject.Name, 1, 255); err != nil {
			return "", "", err
		}
		return "branch", subject.Name, nil
	case CommitSubject:
		if !IsCommitSHA(subject.SHA) {
			return "", "", model.Invalid("commit SHA must be 40 lowercase hexadecimal characters")
		}
		return "commit", subject.SHA, nil
	default:
		return "", "", model.Invalid("subject must be a pull request, issue, branch or commit")
	}
}

// EventName is a GitHub event selector this service accepts; some selectors name Agentplane observations.
type EventName string

const (
	EventPullRequest              EventName = "pull_request"
	EventIssueComment             EventName = "issue_comment"
	EventPullRequestReview        EventName = "pull_request_review"
	EventPullRequestReviewComment EventName = "pull_request_review_comment"
	EventCheckRun                 EventName = "check_run"
	EventCheckSuite               EventName = "check_suite"
	EventStatus                   EventName = "status"
	EventPush                     EventName = "push"
	EventCreate                   EventName = "create"
	EventDelete                   EventName = "delete"
	EventWorkflowRun              EventName = "workflow_run"
	EventWorkflowJob              EventName = "workflow_job"
	EventIssues                   EventName = "issues"
	// EventMergeabilityChanged is an Agentplane observation of a pull request's mergeability, not a GitHub webhook.
	EventMergeabilityChanged EventName = "mergeability_changed"
)

var (
	ciEvents    = []EventName{EventCheckRun, EventCheckSuite, EventStatus, EventWorkflowRun, EventWorkflowJob}
	prEvents    = []EventName{EventPullRequest, EventIssueComment, EventPullRequestReview, EventPullRequestReviewComment, EventMergeabilityChanged}
	issueEvents = []EventName{EventIssues, EventIssueComment}
	refEvents   = []EventName{EventPush, EventCreate, EventDelete}
)

// IsRef reports whether an event can change the head of a branch.
func (e EventName) IsRef() bool { return slices.Contains(refEvents, e) }

// IsCI reports whether an event can match by commit revision.
func (e EventName) IsCI() bool { return slices.Contains(ciEvents, e) }

// EventFilter selects one event name, and optionally some of its `action` values.
type EventFilter struct {
	Event EventName
	// Actions is a set: nil selects every action.
	Actions []string
}

// Validate checks the subject and selector bounds and patterns.
func (s Source) Validate() error {
	if err := model.CheckText("repository", s.Repository, 1, 200); err != nil {
		return err
	}
	if !repositoryPattern.MatchString(s.Repository) {
		return model.Invalid("repository must be owner/name")
	}
	if _, _, err := SubjectIdentity(s.Subject); err != nil {
		return err
	}
	if s.Events == nil {
		return nil
	}
	for _, filter := range s.Events {
		if filter.Actions != nil && len(filter.Actions) == 0 {
			return model.Invalid("an event filter's actions must hold at least one action")
		}
	}
	filters := NormalizeFilters(s.Events)
	if len(filters) < 1 || len(filters) > 32 {
		return model.Invalid("events must hold 1 to 32 filters")
	}
	specific, ci := s.subjectEvents()
	for _, filter := range filters {
		if !slices.Contains(specific, filter.Event) && !(ci && filter.Event.IsCI()) {
			return model.Invalid("event %q is not supported for this GitHub subject", filter.Event)
		}
		if filter.Event == EventMergeabilityChanged && filter.Actions != nil {
			return model.Invalid("event %q does not accept actions", filter.Event)
		}
		if filter.Actions == nil {
			continue
		}
		if len(filter.Actions) > 32 {
			return model.Invalid("an event filter holds at most 32 actions")
		}
		if filter.Event.IsRef() || filter.Event == EventStatus {
			return model.Invalid("event %q has no action selector", filter.Event)
		}
		for _, action := range filter.Actions {
			if len(action) > 64 || !actionPattern.MatchString(action) {
				return model.Invalid("an action is 1 to 64 lowercase letters and underscores")
			}
		}
	}
	return nil
}

// NormalizeFilters orders the filter set by event name and then actions, sorting and deduplicating each action set.
func NormalizeFilters(filters []EventFilter) []EventFilter {
	normalized := make([]EventFilter, len(filters))
	for i, filter := range filters {
		normalized[i] = EventFilter{Event: filter.Event, Actions: normalizeActions(filter.Actions)}
	}
	slices.SortFunc(normalized, func(a, b EventFilter) int {
		return cmp.Or(cmp.Compare(a.Event, b.Event), slices.Compare(a.Actions, b.Actions))
	})
	return slices.CompactFunc(normalized, sameFilter)
}

func sameFilter(a, b EventFilter) bool {
	return a.Event == b.Event && (a.Actions == nil) == (b.Actions == nil) && slices.Equal(a.Actions, b.Actions)
}

func normalizeActions(actions []string) []string {
	if actions == nil {
		return nil
	}
	sorted := slices.Clone(actions)
	slices.Sort(sorted)
	return slices.Compact(sorted)
}

// Equal reports whether two GitHub source selections have the same identity.
func (s Source) Equal(other Source) bool {
	if s.Repository != other.Repository || s.Subject != other.Subject || (s.Events == nil) != (other.Events == nil) {
		return false
	}
	return slices.EqualFunc(NormalizeFilters(s.Events), NormalizeFilters(other.Events), sameFilter)
}
