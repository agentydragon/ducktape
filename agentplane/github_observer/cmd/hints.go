package main

import (
	"context"
	"strconv"
	"strings"

	"github.com/agentydragon/ducktape/agentplane/github_observer/api/readspb"
	githubstate "github.com/agentydragon/ducktape/agentplane/github_observer/internal/sources/github/state"
	"github.com/agentydragon/ducktape/agentplane/github_observer/publicrepo"
	"github.com/agentydragon/ducktape/agentplane/grpc/rpcerror"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

type hintServer struct {
	readspb.UnimplementedGitHubHintsServiceServer
	state *githubstate.State
	appID int64
}

func (s *hintServer) Nudge(ctx context.Context, h *readspb.NudgeRequest) (*readspb.NudgeResponse, error) {
	if !publicrepo.ValidRepository(h.GetRepository()) {
		return nil, status.Error(codes.InvalidArgument, "invalid repository")
	}
	kind, key, feedback := "pull_request", "", ""
	var number int64
	switch target := h.Target.(type) {
	case *readspb.NudgeRequest_Branch:
		kind, key = "branch", target.Branch
		if len(key) > 1024 || strings.ContainsRune(key, 0) {
			return nil, status.Error(codes.InvalidArgument, "invalid branch")
		}
	case *readspb.NudgeRequest_PullRequest:
		number = target.PullRequest
	case *readspb.NudgeRequest_Conversation:
		number, feedback = target.Conversation, "issue_comment"
	case *readspb.NudgeRequest_Reviews:
		number, feedback = target.Reviews, "pull_request_review"
	case *readspb.NudgeRequest_InlineComments:
		number, feedback = target.InlineComments, "pull_request_review_comment"
	}
	if number > 0 {
		key = strconv.FormatInt(number, 10)
	}
	if key == "" {
		return nil, status.Error(codes.InvalidArgument, "missing refresh target")
	}
	if s.state != nil {
		if err := s.state.Nudge(ctx, s.appID, h.Repository.Owner+"/"+h.Repository.Name, kind, key, feedback); err != nil {
			return nil, rpcerror.Fail(ctx, codes.Unavailable, "cannot schedule GitHub refresh", err)
		}
	}
	return &readspb.NudgeResponse{}, nil
}
