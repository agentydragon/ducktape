package policies

import (
	"context"
	"errors"
	"testing"

	"github.com/agentydragon/ducktape/agentplane/action_service/internal/store"
	"github.com/agentydragon/ducktape/agentplane/github_observer/api/readspb"
	"google.golang.org/grpc"
)

type fakeObserver struct {
	err    error
	public bool
}

func (f fakeObserver) GetRepositoryVisibility(_ context.Context, request *readspb.GetRepositoryVisibilityRequest, _ ...grpc.CallOption) (*readspb.GetRepositoryVisibilityResponse, error) {
	if r := request.GetRepository(); r.GetOwner() != "owner" || r.GetName() != "project" {
		return nil, errors.New("wrong repository")
	}
	if f.err != nil {
		return nil, f.err
	}
	return &readspb.GetRepositoryVisibilityResponse{Public: f.public}, nil
}

func TestOnlyConfirmedVisibilityCanAutoApprove(t *testing.T) {
	for _, tc := range []struct {
		name   string
		client readspb.GitHubReadsServiceClient
		want   bool
	}{
		{"unconfigured", nil, false}, {"unavailable", fakeObserver{err: errors.New("unavailable")}, false}, {"private", fakeObserver{}, false}, {"public", fakeObserver{public: true}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			result := (GitHubPublicRepository{}).evaluate(t.Context(), store.ActionIdentity{Name: "get_file_contents"}, map[string]any{"owner": "owner", "repo": "project"}, ObserverVisibility{Client: tc.client})
			_, allow := result.(Matched)
			if allow != tc.want {
				t.Errorf("got %#v, want allow=%t", result, tc.want)
			}
		})
	}
}
