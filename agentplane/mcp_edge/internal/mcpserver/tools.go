package mcpserver

import (
	"context"
	"log/slog"
	"slices"
	"strings"

	pb "github.com/agentydragon/ducktape/agentplane/action_service/api/action_servicepb"
)

// tools serves Action calls using the verified caller's context.
type tools struct {
	core              pb.ActionServiceClient
	logger            *slog.Logger
	maxWaitSeconds    float64
	directWaitSeconds float64
}

type actionIdentity struct {
	Group string `json:"group"`
	Name  string `json:"name"`
}

// lookupGroup reads the caller's current catalog. A missing group is distinct
// from an unavailable one, whose health and executor are still visible.
func (t *tools) lookupGroup(ctx context.Context, key string) (*pb.ActionGroup, error) {
	response, err := t.core.ListActionGroups(ctx, &pb.ListActionGroupsRequest{})
	if err != nil {
		return nil, err
	}
	return findGroup(response, key), nil
}

func findGroup(response *pb.ListActionGroupsResponse, key string) *pb.ActionGroup {
	for _, group := range response.GetActionGroups() {
		if group.GetKey() == key {
			return group
		}
	}
	return nil
}

func sortedGroups(catalog *pb.ListActionGroupsResponse) []*pb.ActionGroup {
	return slices.SortedFunc(slices.Values(catalog.GetActionGroups()), func(a, b *pb.ActionGroup) int {
		return strings.Compare(a.GetKey(), b.GetKey())
	})
}
