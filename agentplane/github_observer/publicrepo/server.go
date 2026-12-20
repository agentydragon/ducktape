package publicrepo

import (
	"context"
	"regexp"

	"github.com/agentydragon/ducktape/agentplane/github_observer/api/readspb"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

type Server struct {
	readspb.UnimplementedGitHubReadsServer
	Visibility *Visibility
}

var component = regexp.MustCompile(`^[A-Za-z0-9_.-]+$`)

func valid(name string) bool {
	return component.MatchString(name) && name != "." && name != ".."
}

func (s *Server) GetRepositoryVisibility(ctx context.Context, repo *readspb.Repository) (*readspb.RepositoryVisibility, error) {
	if !valid(repo.GetOwner()) || !valid(repo.GetName()) || len(repo.GetOwner()) > 100 || len(repo.GetName()) > 100 {
		return nil, status.Error(codes.InvalidArgument, "invalid GitHub repository")
	}
	public, err := s.Visibility.IsPublic(ctx, repo.Owner, repo.Name)
	if err != nil {
		return nil, status.Error(codes.Unavailable, "cannot confirm GitHub visibility")
	}
	return &readspb.RepositoryVisibility{Public: public}, nil
}
