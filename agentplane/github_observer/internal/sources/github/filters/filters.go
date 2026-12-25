package githubfilters

import (
	"strconv"

	githubmodel "github.com/agentydragon/ducktape/agentplane/subscriptions/github/model"
)

// Args binds values in the order their PostgreSQL placeholders are allocated.
// Callers supply literal SQL aliases and column expressions.
type Args []any

func (a *Args) Add(value any) string {
	*a = append(*a, value)
	return "$" + strconv.Itoa(len(*a))
}

// Selection separates unrestricted events from paired event/action filters.
type Selection struct{ Events, ActionEvents, Actions []string }

func Select(filters []githubmodel.EventFilter, prOnly bool) Selection {
	var v Selection
	for _, f := range filters {
		if prOnly && f.Event != githubmodel.EventPullRequest && f.Event != githubmodel.EventPullRequestReview {
			continue
		}
		if f.Actions == nil {
			v.Events = append(v.Events, string(f.Event))
		}
		for _, action := range f.Actions {
			v.ActionEvents = append(v.ActionEvents, string(f.Event))
			v.Actions = append(v.Actions, action)
		}
	}
	return v
}
