package githubfilters

import (
	"strconv"
	"strings"

	githubmodel "github.com/agentydragon/ducktape/agentplane/notification_service/internal/sources/github/model"
)

// Args binds values in the order their PostgreSQL placeholders are allocated.
// Callers supply literal SQL aliases and column expressions.
type Args []any

func (a *Args) Add(value any) string {
	*a = append(*a, value)
	return "$" + strconv.Itoa(len(*a))
}

// EventClause matches an event and its optional action set in raw or generated activity.
func (a *Args) EventClause(filter githubmodel.EventFilter, event, action string) string {
	part := event + " = " + a.Add(string(filter.Event))
	if filter.Actions != nil {
		actions := make([]string, len(filter.Actions))
		for i, value := range filter.Actions {
			actions[i] = a.Add(value)
		}
		part += " AND " + action + " IN (" + strings.Join(actions, ", ") + ")"
	}
	return part
}

// CommitObservationClause returns an empty string when no generated commit facts are selected.
func (a *Args) CommitObservationClause(alias string, selection githubmodel.CommitObservationSelection) string {
	var selected []string
	if selection.CheckRuns {
		part := alias + ".event = " + a.Add(string(githubmodel.EventCheckRun))
		if selection.CompletedCheckRunsOnly {
			part += " AND " + alias + ".payload->>'status' = " + a.Add(string(githubmodel.CheckRunCompleted))
		}
		selected = append(selected, "("+part+")")
	}
	if selection.CommitStatuses {
		selected = append(selected, "("+alias+".event = "+a.Add(string(githubmodel.EventStatus))+")")
	}
	return anySelected(selected)
}

// PRStateClause returns an empty string when there are no lifecycle or review events to read.
func (a *Args) PRStateClause(alias string, source githubmodel.Source) string {
	var selected []string
	for _, filter := range source.Filters() {
		if filter.Event == githubmodel.EventPullRequest || filter.Event == githubmodel.EventPullRequestReview {
			part := a.EventClause(filter, alias+".event", alias+".payload->>'action'")
			selected = append(selected, "("+part+")")
		}
	}
	return anySelected(selected)
}

func anySelected(selected []string) string {
	if len(selected) == 0 {
		return ""
	}
	return "(" + strings.Join(selected, " OR ") + ")"
}
