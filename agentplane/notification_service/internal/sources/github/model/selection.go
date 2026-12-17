package model

import "slices"

// CommitObservationSelection is the native fact set selected by a GitHub source.
type CommitObservationSelection struct {
	CheckRuns              bool
	CompletedCheckRunsOnly bool
	CommitStatuses         bool
}

// subjectEvents lists the subject-specific events, all selected by default.
// Subjects with revisions also support CI, with narrower defaults.
func (s Source) subjectEvents() (specific []EventName, ci bool) {
	switch s.Subject.(type) {
	case PullRequestSubject:
		return prEvents, true
	case IssueSubject:
		return issueEvents, false
	case BranchSubject:
		return refEvents, true
	default: // A fixed commit has only CI events.
		return nil, true
	}
}

// Filters returns the named event filters, or the defaults for the subject when Events is nil.
func (s Source) Filters() []EventFilter {
	if s.Events != nil {
		return s.Events
	}
	specific, ci := s.subjectEvents()
	var filters []EventFilter
	if ci {
		filters = []EventFilter{{Event: EventStatus}, {Event: EventCheckRun, Actions: []string{"completed"}}}
	}
	for _, event := range specific {
		filters = append(filters, EventFilter{Event: event})
	}
	return filters
}

// BranchHeadObservationsSelected reports whether a branch follower selected ref activity. A current-head
// observation complements those webhooks; it is never presented as a GitHub push delivery.
func (s Source) BranchHeadObservationsSelected() bool {
	if _, ok := s.Subject.(BranchSubject); !ok {
		return false
	}
	for _, filter := range s.Filters() {
		if filter.Event.IsRef() {
			return true
		}
	}
	return false
}

// CommitObservationSelection reports which generated commit facts a PR source selects.
// Explicit check-run actions match raw webhooks only. The default completed filter also selects native facts.
func (s Source) CommitObservationSelection() CommitObservationSelection {
	if _, ok := s.Subject.(PullRequestSubject); !ok {
		return CommitObservationSelection{}
	}
	selection := CommitObservationSelection{CompletedCheckRunsOnly: s.Events == nil}
	for _, filter := range s.Filters() {
		switch filter.Event {
		case EventCheckRun:
			if s.Events == nil || filter.Actions == nil {
				selection.CheckRuns = true
			}
		case EventStatus:
			selection.CommitStatuses = true
		}
	}
	return selection
}

// CommentEvents selects current PR comment versions. An action filter asks for
// a webhook occurrence, which GitHub's list endpoints cannot reconstruct.
func (s Source) CommentEvents() []EventName {
	if _, ok := s.Subject.(PullRequestSubject); !ok {
		return nil
	}
	return SelectedCommentEvents(s.Filters())
}

func SelectedCommentEvents(filters []EventFilter) []EventName {
	var selected []EventName
	for _, filter := range filters {
		if filter.Actions == nil && (filter.Event == EventIssueComment || filter.Event == EventPullRequestReviewComment) &&
			!slices.Contains(selected, filter.Event) {
			selected = append(selected, filter.Event)
		}
	}
	return selected
}

// SelectedCIEvents returns distinct CI event names in a stable order for revision matching.
// Missing filters leave the projection unknown. A known selection without CI returns an empty array.
func SelectedCIEvents(filters []EventFilter) []string {
	if filters == nil {
		return nil
	}
	events := make([]string, 0, len(ciEvents))
	for _, event := range ciEvents {
		if slices.ContainsFunc(filters, func(f EventFilter) bool { return f.Event == event }) {
			events = append(events, string(event))
		}
	}
	return events
}

// CIEvents returns the GitHub events that can match a commit's CI observations.
func CIEvents() []EventName {
	return slices.Clone(ciEvents)
}
