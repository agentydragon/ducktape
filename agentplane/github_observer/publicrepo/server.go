package publicrepo

import (
	"context"
	"regexp"

	"github.com/agentydragon/ducktape/agentplane/github_observer/api/readspb"
	"github.com/agentydragon/ducktape/agentplane/grpc/rpcerror"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

type Server struct {
	readspb.UnimplementedGitHubReadsServiceServer
	Visibility *Visibility
}

var component = regexp.MustCompile(`^[A-Za-z0-9_.-]+$`)

func valid(name string) bool {
	return component.MatchString(name) && name != "." && name != ".."
}

func ValidRepository(repo *readspb.Repository) bool {
	return len(repo.GetOwner()) <= 100 && len(repo.GetName()) <= 100 && valid(repo.GetOwner()) && valid(repo.GetName())
}

func (s *Server) GetRepositoryVisibility(ctx context.Context, request *readspb.GetRepositoryVisibilityRequest) (*readspb.GetRepositoryVisibilityResponse, error) {
	repo := request.GetRepository()
	if !ValidRepository(repo) {
		return nil, status.Error(codes.InvalidArgument, "invalid GitHub repository")
	}
	public, err := s.Visibility.IsPublic(ctx, repo.Owner, repo.Name)
	if err != nil {
		return nil, rpcerror.Fail(ctx, codes.Unavailable, "cannot confirm GitHub visibility", err)
	}
	return &readspb.GetRepositoryVisibilityResponse{Public: public}, nil
}
