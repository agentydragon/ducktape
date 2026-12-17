package runtimeproxy

import (
	"context"
	"net"
	"slices"
	"strconv"

	environmentpb "github.com/agentydragon/ducktape/agentplane/environments/v1"
	sandboxapi "github.com/agentydragon/ducktape/agentplane/sandboxes/api"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// Inventory receives the replica's one assignment watch, including shadow targets.
func (g *Server) Inventory() *ShadowInventory { return &g.inventory }

func (g *Server) canary(uid string) bool { return slices.Contains(g.config.AssignmentCanaryUIDs, uid) }

func (g *Server) enqueueCanary(a *environmentpb.RuntimeAssignment) {
	if g.canary(a.EnvironmentUid) && a.EnvironmentName != "" {
		g.observerQueue.Add(a.EnvironmentName)
	}
}

// Completed frames are immutable. A watch outage retains the last observer but
// closes new admission until the replacement snapshot is complete.
func (g *Server) assignment(uid string) (*environmentpb.RuntimeAssignment, bool) {
	g.inventory.mu.RLock()
	defer g.inventory.mu.RUnlock()
	return g.inventory.assignments[uid], g.inventory.synced
}

func matchesEndpoint(a *environmentpb.RuntimeAssignment, d runtimeDestination) bool {
	return a != nil && a.EnvironmentUid == d.identity.Uid && a.EnvironmentName == d.identity.Name &&
		a.IncarnationUid != "" && a.IncarnationUid == d.podUID && a.ExpectedPeerUri != "" && a.ExpectedPeerUri == d.peerURI &&
		net.JoinHostPort(a.Host, strconv.Itoa(int(a.Port))) == d.target
}

func (g *Server) discoveryDestination(ctx context.Context, sb *sandboxapi.Sandbox) (runtimeDestination, error) {
	uid := string(sb.UID)
	if !g.canary(uid) {
		return g.runtimeDestination(ctx, sb)
	}
	a, synced := g.assignment(uid)
	if !synced {
		return runtimeDestination{}, status.Error(codes.Unavailable, "Runtime assignment watch is not synchronized")
	}
	if a.GetIncarnationUid() == "" {
		return runtimeDestination{}, status.Error(codes.Unavailable, "Runtime assignment withdrawn")
	}
	// Retain independent workload ownership and credential checks before dialing.
	d, err := g.runtimeDestination(ctx, sb)
	if err != nil {
		return runtimeDestination{}, err
	}
	if !matchesEndpoint(a, d) {
		return runtimeDestination{}, status.Error(codes.Unavailable, "Runtime assignment does not match workload")
	}
	return d, nil
}

// Check the row read for this request as well as the watch: neither a delayed
// notification nor a stale assignment can admit a new call to an old boot.
func (g *Server) assignmentAdmits(view sandboxView, c *runtimeConnection, allowDrain bool) bool {
	uid := view.identity.Uid
	if !g.canary(uid) {
		return true
	}
	a, synced := g.assignment(uid)
	row := view.assignment
	if !synced || row == nil || row.Generation <= 0 || uint64(row.Generation) != a.GetGeneration() || !matchesEndpoint(a, c.destination) {
		return false
	}
	if a.Admission != row.Admission || a.AcceptedBootId != row.AcceptedBootID || a.IncarnationUid != row.IncarnationUID || a.ExpectedPeerUri != row.ExpectedPeerURI || a.Host != row.Host {
		return false
	}
	if allowDrain && a.Admission == sandboxapi.RuntimeDraining {
		return a.AcceptedBootId == "" || a.AcceptedBootId == c.bootID
	}
	return a.Admission == sandboxapi.RuntimeServing && a.AcceptedBootId != "" && a.AcceptedBootId == c.bootID
}
