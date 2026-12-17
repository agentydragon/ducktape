package runtimeproxy

import (
	"sync"
	"time"

	environmentpb "github.com/agentydragon/ducktape/agentplane/environments/v1"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"
)

// Attempt metadata is diagnostic only. Observer workers serialize replacements
// per Sandbox. Sampling never calls holder, dials a workload or admits a call.
type attempt struct {
	destination runtimeDestination
	generation  uint64
	state       environmentpb.RuntimeConnectionState
	lastContact time.Time
}

func (c *connections) beginAttempt(d runtimeDestination) *attempt {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.attempts == nil {
		c.attempts = make(map[string]*attempt)
	}
	c.generation++
	a := &attempt{destination: d, generation: c.generation, state: environmentpb.RuntimeConnectionState_RUNTIME_CONNECTION_STATE_UNAVAILABLE}
	c.attempts[d.identity.Uid] = a
	return a
}

func (c *connections) failed(a *attempt, state environmentpb.RuntimeConnectionState) {
	c.mu.Lock()
	defer c.mu.Unlock()
	a.state = state
}

func (c *connections) forgetAttempt(d runtimeDestination) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if a := c.attempts[d.identity.Uid]; a != nil && a.destination.equal(d) {
		delete(c.attempts, d.identity.Uid)
	}
}

func (c *connections) contact(connection *runtimeConnection, now time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	uid := connection.identity.Uid
	if a := c.attempts[uid]; a != nil && c.local[uid] == connection {
		a.lastContact = now
	}
}

// ShadowInventory stages a complete replacement before publishing it. The last
// completed inventory stays visible (unsynchronized) across a watch outage.
type ShadowInventory struct {
	mu          sync.RWMutex
	assignments map[string]*environmentpb.RuntimeAssignment
	changed     func(*environmentpb.RuntimeAssignment)
	synced      bool
}

func (s *ShadowInventory) Follow(recv func() (*environmentpb.WatchRuntimeAssignmentsResponse, error)) error {
	return s.FollowWithTimeout(30*time.Second, recv)
}

// FollowWithTimeout expires synchronization when a watch stops delivering frames or a replacement snapshot never
// completes. The caller closes the stream after this returns, unblocking the receive started for the timed-out frame.
func (s *ShadowInventory) FollowWithTimeout(timeout time.Duration, recv func() (*environmentpb.WatchRuntimeAssignmentsResponse, error)) error {
	if timeout <= 0 {
		return status.Error(codes.InvalidArgument, "Runtime assignment watch timeout must be positive")
	}
	defer func() { s.mu.Lock(); s.synced = false; s.mu.Unlock() }()
	staged := map[string]*environmentpb.RuntimeAssignment{}
	var snapshotStarted time.Time
	for {
		frame, err := receiveAssignmentFrame(timeout, recv)
		if err != nil {
			return err
		}
		if !snapshotStarted.IsZero() && time.Since(snapshotStarted) >= timeout {
			return status.Error(codes.DeadlineExceeded, "Runtime assignment snapshot did not complete in time")
		}
		switch {
		case frame.GetSnapshot() != nil:
			if snapshotStarted.IsZero() {
				snapshotStarted = time.Now()
			}
			for _, a := range frame.GetSnapshot().Assignments {
				if a.GetEnvironmentUid() == "" || a.Generation == 0 || staged[a.EnvironmentUid] != nil {
					return status.Error(codes.InvalidArgument, "invalid assignment snapshot")
				}
				staged[a.EnvironmentUid] = a
			}
		case frame.GetSnapshotComplete() != nil:
			s.mu.Lock()
			previous := s.assignments
			s.assignments = staged
			s.synced = true
			s.mu.Unlock()
			snapshotStarted = time.Time{}
			if s.changed != nil {
				for uid, a := range previous {
					if staged[uid].GetEnvironmentName() != a.EnvironmentName {
						s.changed(a)
					}
				}
				for _, a := range staged {
					s.changed(a)
				}
			}
			staged = map[string]*environmentpb.RuntimeAssignment{}
		default:
			return status.Error(codes.InvalidArgument, "unexpected assignment frame")
		}
	}
}

func receiveAssignmentFrame(timeout time.Duration, recv func() (*environmentpb.WatchRuntimeAssignmentsResponse, error)) (*environmentpb.WatchRuntimeAssignmentsResponse, error) {
	type result struct {
		frame *environmentpb.WatchRuntimeAssignmentsResponse
		err   error
	}
	received := make(chan result, 1)
	go func() {
		frame, err := recv()
		received <- result{frame: frame, err: err}
	}()
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case result := <-received:
		return result.frame, result.err
	case <-timer.C:
		return nil, status.Error(codes.DeadlineExceeded, "Runtime assignment watch stopped delivering frames")
	}
}

func (g *Server) ShadowReport(s *ShadowInventory) *environmentpb.RuntimeReport {
	s.mu.RLock()
	defer s.mu.RUnlock()
	c := g.connections
	c.mu.RLock()
	defer c.mu.RUnlock()
	report := &environmentpb.RuntimeReport{Synchronized: s.synced}
	for uid, assignment := range s.assignments {
		o := &environmentpb.RuntimeObservation{EnvironmentUid: uid, AssignmentGeneration: assignment.Generation, State: environmentpb.RuntimeConnectionState_RUNTIME_CONNECTION_STATE_UNAVAILABLE}
		if a := c.attempts[uid]; a != nil {
			o.IncarnationUid = a.destination.podUID
			o.Endpoint = a.destination.target
			o.PeerUri = a.destination.peerURI
			o.ConnectionGeneration = a.generation
			o.State = a.state
			if conn := c.local[uid]; conn != nil && conn.podUID == o.IncarnationUid && !a.lastContact.IsZero() {
				o.BootId = conn.bootID
				o.LastContact = timestamppb.New(a.lastContact)
				o.State = environmentpb.RuntimeConnectionState_RUNTIME_CONNECTION_STATE_CONNECTED
			}
		}
		report.Observations = append(report.Observations, o)
	}
	return report
}
