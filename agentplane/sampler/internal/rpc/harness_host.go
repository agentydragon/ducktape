package rpc

import (
	"context"
	"maps"
	"slices"
	"sync"
	"time"

	"github.com/agentydragon/ducktape/agentplane/grpc/streaming"
	"github.com/agentydragon/ducktape/agentplane/harness_host"
	harnesshostpb "github.com/agentydragon/ducktape/agentplane/harness_host/harnesshostpb"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/sessionstore"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
)

// HarnessHost exposes the sampler's admission, immutable creation and command fencing.
type HarnessHost struct {
	harnesshostpb.UnimplementedHarnessHostServer
	Sampler
	// WatchStop closes when the listener starts draining outstanding RPCs.
	WatchStop <-chan struct{}
}

func (s *HarnessHost) ListSessions(ctx context.Context, _ *harnesshostpb.ListSessionsRequest) (*harnesshostpb.ListSessionsResponse, error) {
	ctx, cancel, principal, err := s.admitted(ctx)
	defer cancel()
	if err != nil {
		return nil, err
	}
	sessions, err := s.Store.HostSessions(ctx, principal)
	if err != nil {
		return nil, samplerError(ctx, err)
	}
	if err := grpc.SetHeader(ctx, metadata.Pairs(harnesshost.SessionVersionMetadataKey, harnesshost.SessionVersion)); err != nil {
		return nil, err
	}
	return &harnesshostpb.ListSessionsResponse{Sessions: sessions}, nil
}

func (s *HarnessHost) WatchSessions(_ *harnesshostpb.WatchSessionsRequest, stream grpc.ServerStreamingServer[harnesshostpb.WatchSessionsResponse]) error {
	_, cancelAdmission, _, admissionErr := s.admitted(stream.Context())
	cancelAdmission()
	if admissionErr != nil {
		return admissionErr
	}
	// Keep distinct Session IDs even when a burst coalesces into one signal.
	var mu sync.Mutex
	pending := make(map[string]struct{})
	changed := make(chan struct{}, 1)
	gap, unsubscribe, err := s.Wakeups.SubscribePayload(sessionstore.ActivityChannel, func(id string) {
		mu.Lock()
		defer mu.Unlock()
		if len(pending) == 0 {
			changed <- struct{}{}
		}
		pending[id] = struct{}{}
	})
	if err != nil {
		return samplerError(stream.Context(), err)
	}
	defer unsubscribe()
	if err := stream.SendHeader(metadata.Pairs(harnesshost.SessionVersionMetadataKey, harnesshost.SessionVersion)); err != nil {
		return err
	}
	send := func(message *harnesshostpb.WatchSessionsResponse) error {
		return streaming.SendWithin(stream.Context(), s.Settings.RPCTimeout(), stream.Send, message)
	}
	var previous map[string]*harnesshostpb.Session
	var ids []string
	generation := s.Wakeups.Generation()
	for {
		// Subscribe before reading, so a commit racing the snapshot leaves a wakeup.
		// Recheck service admission for every batch; do not bind the stream's lifetime
		// to the unary RPC timeout or poll the database while it is idle.
		if !s.Wakeups.Connected() || s.Wakeups.Generation() != generation {
			return status.Error(codes.Unavailable, "Session status wakeups disconnected")
		}
		ctx, cancel, principal, err := s.admitted(stream.Context())
		if err != nil {
			cancel()
			return err
		}
		sessions, err := s.Store.HostSessionsByID(ctx, principal, ids)
		mapped := samplerError(ctx, err)
		cancel()
		if err != nil {
			return mapped
		}
		if !s.Wakeups.Connected() || s.Wakeups.Generation() != generation {
			return status.Error(codes.Unavailable, "Session status wakeups changed; reconnect for a fresh snapshot")
		}
		if len(sessions) < len(ids) {
			// A missing row may simply belong to another service. Only removal
			// of a previously visible Session requires reconciliation.
			visible := make(map[string]bool, len(sessions))
			for _, session := range sessions {
				visible[session.SessionId] = true
			}
			for _, id := range ids {
				if previous[id] != nil && !visible[id] {
					return status.Error(codes.Unavailable, "Session removed; reconnect for a fresh snapshot")
				}
			}
		}
		if err := sendSessionChanges(previous, sessions, send); err != nil {
			return err
		}
		if previous == nil {
			previous = make(map[string]*harnesshostpb.Session, len(sessions))
		}
		for _, session := range sessions {
			previous[session.SessionId] = session
		}
		if err := s.waitForSessionsChange(stream.Context(), changed, gap); err != nil {
			return err
		}
		mu.Lock()
		batch := pending
		pending = make(map[string]struct{})
		mu.Unlock()
		if _, unknown := batch[""]; unknown {
			return status.Error(codes.Unavailable, "Unkeyed activity; reconnect for a fresh snapshot")
		}
		ids = slices.Collect(maps.Keys(batch))
	}
}

// The first snapshot needs a checkpoint even when empty. Later activity wakeups
// may affect only a different caller's Sessions or leave visible status unchanged.
func sendSessionChanges(previous map[string]*harnesshostpb.Session, sessions []*harnesshostpb.Session, send func(*harnesshostpb.WatchSessionsResponse) error) error {
	checkpoint := previous == nil
	for _, session := range sessions {
		if proto.Equal(previous[session.SessionId], session) {
			continue
		}
		if err := send(&harnesshostpb.WatchSessionsResponse{Update: &harnesshostpb.WatchSessionsResponse_Upsert{Upsert: session}}); err != nil {
			return err
		}
		checkpoint = true
	}
	if !checkpoint {
		return nil
	}
	return send(&harnesshostpb.WatchSessionsResponse{Update: &harnesshostpb.WatchSessionsResponse_CaughtUp{CaughtUp: &harnesshostpb.CaughtUp{}}})
}

// Revalidate idle streams without polling Session rows. Only a Postgres wakeup
// permits another status read.
func (s *HarnessHost) waitForSessionsChange(ctx context.Context, changed, gap <-chan struct{}) error {
	timer := time.NewTicker(30 * time.Second)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return status.FromContextError(ctx.Err()).Err()
		case <-s.WatchStop:
			return status.Error(codes.Unavailable, "Sampler is shutting down; reconnect for a fresh Session snapshot")
		case <-gap:
			return status.Error(codes.Unavailable, "Session status wakeups disconnected")
		case <-changed:
			return nil
		case <-timer.C:
			_, cancel, _, err := s.admitted(ctx)
			cancel()
			if err != nil {
				return err
			}
		}
	}
}
