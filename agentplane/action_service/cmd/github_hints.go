package main

import (
	"context"
	"encoding/json"
	"log/slog"

	"github.com/agentydragon/ducktape/agentplane/action_service/internal/store"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/worker"
	"github.com/agentydragon/ducktape/agentplane/github_observer/api/readspb"
)

// The sender shares the Observer peer's deadline. Never block an execution or
// retain its result while Observer is slow or unavailable.
type githubHints chan *readspb.NudgeRequest

func (h githubHints) run(ctx context.Context, client readspb.GitHubHintsServiceClient) {
	for {
		select {
		case <-ctx.Done():
			return
		case hint := <-h:
			if _, err := client.Nudge(ctx, hint); err != nil && ctx.Err() == nil {
				slog.Warn("GitHub Observer refresh hint failed", "error", err)
			}
		}
	}
}

type hintingExecutor struct {
	worker.Executor
	contracts map[string]string
	hints     githubHints
}

func (e hintingExecutor) Execute(ctx context.Context, request store.ExecutionRequest, lease *worker.Lease) (store.ExecutionOutcome, error) {
	outcome, err := e.Executor.Execute(ctx, request, lease)
	if err == nil && outcome.State == store.ExecutionSucceeded {
		if hint := githubHint(e.contracts[request.Action.Name], request.Arguments, outcome.Result); hint != nil {
			select {
			case e.hints <- hint:
			default:
			}
		}
	}
	return outcome, err
}

// Only reviewed GitHub bindings can supply these contract IDs. An MCP tool
// error can be a successfully completed MCP exchange.
func githubHint(contract string, args, result json.RawMessage) *readspb.NudgeRequest {
	var a struct {
		Owner, Repo, Branch string
		PullNumber          int64
		IssueNumber         int64 `json:"issue_number"`
	}
	var answer struct {
		IsError bool `json:"isError"`
	}
	switch contract {
	case "github.push_files", "github.create_branch", "github.create_or_update_file", "github.delete_file",
		"github.update_pull_request", "github.update_pull_request_branch", "github.merge_pull_request",
		"github.add_issue_comment", "github.pull_request_review_write", "github.add_reply_to_pull_request_comment":
	default:
		return nil
	}
	if json.Unmarshal(args, &a) != nil || a.Owner == "" || a.Repo == "" || json.Unmarshal(result, &answer) != nil || answer.IsError {
		return nil
	}
	hint := &readspb.NudgeRequest{Repository: &readspb.Repository{Owner: a.Owner, Name: a.Repo}}
	switch contract {
	case "github.push_files", "github.create_branch", "github.create_or_update_file", "github.delete_file":
		if a.Branch == "" {
			return nil
		}
		hint.Target = &readspb.NudgeRequest_Branch{Branch: a.Branch}
	case "github.add_issue_comment":
		if a.IssueNumber <= 0 {
			return nil
		}
		hint.Target = &readspb.NudgeRequest_Conversation{Conversation: a.IssueNumber}
	default:
		if a.PullNumber <= 0 {
			return nil
		}
		switch contract {
		case "github.pull_request_review_write":
			hint.Target = &readspb.NudgeRequest_Reviews{Reviews: a.PullNumber}
		case "github.add_reply_to_pull_request_comment":
			hint.Target = &readspb.NudgeRequest_InlineComments{InlineComments: a.PullNumber}
		default:
			hint.Target = &readspb.NudgeRequest_PullRequest{PullRequest: a.PullNumber}
		}
	}
	return hint
}
