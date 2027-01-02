// Package sourcecodec shares the subscription wire format across the two services.
package sourcecodec

import (
	"fmt"
	"slices"

	"github.com/agentydragon/ducktape/agentplane/subscriptions/api/notificationspb"
	githubmodel "github.com/agentydragon/ducktape/agentplane/subscriptions/github/model"
	"github.com/agentydragon/ducktape/agentplane/subscriptions/model"
	"github.com/google/uuid"
	"google.golang.org/protobuf/proto"
)

// Canonical validates the immutable request before comparing creation retries.
// The provider still authorizes access to the actual target.
func Canonical(source *notificationspb.Source) (string, []byte, error) {
	var provider string
	var normalized *notificationspb.Source
	switch p := source.GetProvider().(type) {
	case *notificationspb.Source_Session:
		target := p.Session.GetSessionId()
		id, err := uuid.Parse(target)
		if err != nil || id == uuid.Nil || id.String() != target {
			return "", nil, model.Invalid("expected a canonical nonzero Session UUID")
		}
		events := slices.Clone(p.Session.GetEvents())
		for _, event := range events {
			if _, known := notificationspb.SessionEventName_name[int32(event)]; !known || event == notificationspb.SessionEventName_SESSION_EVENT_NAME_UNSPECIFIED {
				return "", nil, model.Invalid("invalid Session event %s", event)
			}
		}
		slices.Sort(events)
		provider = "sessions"
		normalized = &notificationspb.Source{Provider: &notificationspb.Source_Session{
			Session: &notificationspb.SessionSource{SessionId: target, Events: slices.Compact(events)},
		}}
	case *notificationspb.Source_Threads:
		id, err := uuid.Parse(p.Threads.GetThreadId())
		if err != nil || id == uuid.Nil || p.Threads.GetAfterChange() < 0 {
			return "", nil, model.Invalid("invalid Thread ID or change number")
		}
		provider = "threads"
		normalized = &notificationspb.Source{Provider: &notificationspb.Source_Threads{Threads: &notificationspb.ThreadSource{ThreadId: id.String(), AfterChange: p.Threads.GetAfterChange()}}}
	case *notificationspb.Source_Actions:
		id, err := uuid.Parse(p.Actions.GetRequestId())
		if err != nil || p.Actions.GetAfterSequence() < 0 {
			return "", nil, model.Invalid("invalid Action request ID or sequence")
		}
		provider = "actions"
		normalized = &notificationspb.Source{Provider: &notificationspb.Source_Actions{Actions: &notificationspb.ActionsSource{RequestId: id.String(), AfterSequence: p.Actions.GetAfterSequence()}}}
	case *notificationspb.Source_Github:
		g, err := GitHub(p.Github)
		if err != nil {
			return "", nil, err
		}
		if err := g.Validate(); err != nil {
			return "", nil, err
		}
		provider = "github"
		gh := &notificationspb.GitHubSource{Repository: g.Repository, Subject: p.Github.Subject}
		for _, f := range githubmodel.NormalizeFilters(g.Events) {
			name, err := EventName(f.Event)
			if err != nil {
				return "", nil, err
			}
			gh.Events = append(gh.Events, &notificationspb.GitHubEventFilter{Event: name, Actions: f.Actions})
		}
		normalized = &notificationspb.Source{Provider: &notificationspb.Source_Github{Github: gh}}
	default:
		return "", nil, model.Invalid("expected an Action, GitHub, Session or Thread source")
	}
	data, err := proto.MarshalOptions{Deterministic: true}.Marshal(normalized)
	return provider, data, err
}

func GitHub(source *notificationspb.GitHubSource) (githubmodel.Source, error) {
	subject, err := subjectBody(source.GetSubject())
	if err != nil {
		return githubmodel.Source{}, err
	}
	github := githubmodel.Source{Repository: source.GetRepository(), Subject: subject}
	for _, filter := range source.GetEvents() {
		name, err := eventNameBody(filter.GetEvent())
		if err != nil {
			return githubmodel.Source{}, err
		}
		github.Events = append(github.Events, githubmodel.EventFilter{Event: name, Actions: filter.GetActions()})
	}
	return github, nil
}

func subjectBody(subject *notificationspb.GitHubSubject) (githubmodel.Subject, error) {
	switch kind := subject.GetSubject().(type) {
	case *notificationspb.GitHubSubject_PullRequest:
		return githubmodel.PullRequestSubject{Number: int64(kind.PullRequest.GetNumber()), PollAfterMerge: kind.PullRequest.GetPollAfterMerge()}, nil
	case *notificationspb.GitHubSubject_Issue:
		return githubmodel.IssueSubject{Number: int64(kind.Issue.GetNumber())}, nil
	case *notificationspb.GitHubSubject_Branch:
		return githubmodel.BranchSubject{Name: kind.Branch.GetName()}, nil
	case *notificationspb.GitHubSubject_Commit:
		return githubmodel.CommitSubject{SHA: kind.Commit.GetSha()}, nil
	default:
		return nil, model.Invalid("subject must be a pull request, issue, branch or commit")
	}
}

func eventNameBody(name notificationspb.GitHubEventName) (githubmodel.EventName, error) {
	for _, known := range eventNames {
		if known.view == name {
			return known.store, nil
		}
	}
	return "", model.Invalid("event %s is not a GitHub event this service accepts", name)
}

var eventNames = []struct {
	view  notificationspb.GitHubEventName
	store githubmodel.EventName
}{
	{notificationspb.GitHubEventName_GITHUB_EVENT_NAME_PULL_REQUEST, githubmodel.EventPullRequest},
	{notificationspb.GitHubEventName_GITHUB_EVENT_NAME_ISSUE_COMMENT, githubmodel.EventIssueComment},
	{notificationspb.GitHubEventName_GITHUB_EVENT_NAME_PULL_REQUEST_REVIEW, githubmodel.EventPullRequestReview},
	{notificationspb.GitHubEventName_GITHUB_EVENT_NAME_PULL_REQUEST_REVIEW_COMMENT, githubmodel.EventPullRequestReviewComment},
	{notificationspb.GitHubEventName_GITHUB_EVENT_NAME_CHECK_RUN, githubmodel.EventCheckRun},
	{notificationspb.GitHubEventName_GITHUB_EVENT_NAME_CHECK_SUITE, githubmodel.EventCheckSuite},
	{notificationspb.GitHubEventName_GITHUB_EVENT_NAME_STATUS, githubmodel.EventStatus},
	{notificationspb.GitHubEventName_GITHUB_EVENT_NAME_PUSH, githubmodel.EventPush},
	{notificationspb.GitHubEventName_GITHUB_EVENT_NAME_CREATE, githubmodel.EventCreate},
	{notificationspb.GitHubEventName_GITHUB_EVENT_NAME_DELETE, githubmodel.EventDelete},
	{notificationspb.GitHubEventName_GITHUB_EVENT_NAME_WORKFLOW_RUN, githubmodel.EventWorkflowRun},
	{notificationspb.GitHubEventName_GITHUB_EVENT_NAME_WORKFLOW_JOB, githubmodel.EventWorkflowJob},
	{notificationspb.GitHubEventName_GITHUB_EVENT_NAME_ISSUES, githubmodel.EventIssues},
	{notificationspb.GitHubEventName_GITHUB_EVENT_NAME_MERGEABILITY_CHANGED, githubmodel.EventMergeabilityChanged},
}

func EventName(name githubmodel.EventName) (notificationspb.GitHubEventName, error) {
	for _, known := range eventNames {
		if known.store == name {
			return known.view, nil
		}
	}
	return 0, fmt.Errorf("stored GitHub event %q is unknown", name)
}
