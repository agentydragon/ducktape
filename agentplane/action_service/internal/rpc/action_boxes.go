package rpc

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"

	"github.com/agentydragon/ducktape/agentplane/action_service/api/contracts/operator_action_servicepb"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/admission/grpcgate"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/store"
	"github.com/agentydragon/ducktape/agentplane/action_service/sandbox"
	"github.com/agentydragon/ducktape/agentplane/action_service/sandbox/contract"
	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/emptypb"
	"google.golang.org/protobuf/types/known/timestamppb"
)

// ActionBoxes is the box inventory of each sandbox Action group, by group key.
type ActionBoxes map[string]*sandbox.Inventory

// boxKey is what ActionBoxKey names, as a map key.
type boxKey struct {
	group, callerUID, name string
}

// WatchActionBoxes sends the boxes, then an upsert or removal of each that changes. It reads them again on every
// change to a box's Pod and every commit to a request, which is when an exec starts.
func (s *OperatorService) WatchActionBoxes(_ *operator_action_servicepb.WatchActionBoxesRequest, stream grpc.ServerStreamingServer[operator_action_servicepb.WatchActionBoxesResponse]) error {
	ctx := stream.Context()
	writeCtx, stopWrites := watchWriteContext(ctx, s.gate)
	defer stopWrites()
	// Both are followed before the first read, so a change in between is not missed.
	commits, unsubscribe, err := s.updates.Subscribe(store.UpdatesChannel)
	if err != nil {
		return err
	}
	defer unsubscribe()
	sources := []<-chan struct{}{commits}
	for _, group := range slices.Sorted(maps.Keys(s.boxes)) {
		sources = append(sources, s.boxes[group].Changes(ctx))
	}
	changes := merged(ctx, sources)
	// shown is each box as the client holds it; nil until the opening is sent.
	var shown map[boxKey]*operator_action_servicepb.ActionBox
	for {
		current, err := s.actionBoxes(ctx)
		if err != nil {
			return err
		}
		for _, frame := range boxFrames(shown, current) {
			if err := send(ctx, writeCtx, s.gate, stream, frame); err != nil {
				return err
			}
		}
		shown = current
		err = (follower{gate: s.gate, updates: changes}).changed(ctx)
		if errors.Is(err, grpcgate.ErrDraining) {
			// A planned renewal, as for WatchActionRequests.
			return send(ctx, ctx, s.gate, stream, &operator_action_servicepb.WatchActionBoxesResponse{
				Frame: &operator_action_servicepb.WatchActionBoxesResponse_ReconnectRequired{ReconnectRequired: &emptypb.Empty{}},
			})
		}
		if err != nil {
			return err
		}
	}
}

// boxFrames moves a client holding shown to current: an upsert of each box that is new or differs, a removal of each
// that is gone, and caught_up after the opening, which is when shown is nil.
func boxFrames(shown, current map[boxKey]*operator_action_servicepb.ActionBox) []*operator_action_servicepb.WatchActionBoxesResponse {
	var frames []*operator_action_servicepb.WatchActionBoxesResponse
	for _, key := range sortedBoxKeys(current) {
		if held, sent := shown[key]; !sent || !proto.Equal(held, current[key]) {
			frames = append(frames, &operator_action_servicepb.WatchActionBoxesResponse{
				Frame: &operator_action_servicepb.WatchActionBoxesResponse_Upsert{Upsert: current[key]},
			})
		}
	}
	for _, key := range sortedBoxKeys(shown) {
		if _, stays := current[key]; !stays {
			frames = append(frames, &operator_action_servicepb.WatchActionBoxesResponse{
				Frame: &operator_action_servicepb.WatchActionBoxesResponse_Removed{Removed: shown[key].GetKey()},
			})
		}
	}
	if shown == nil {
		frames = append(frames, &operator_action_servicepb.WatchActionBoxesResponse{
			Frame: &operator_action_servicepb.WatchActionBoxesResponse_CaughtUp{CaughtUp: &emptypb.Empty{}},
		})
	}
	return frames
}

// merged signals, coalesced, whenever any of sources does, until ctx ends.
func merged(ctx context.Context, sources []<-chan struct{}) <-chan struct{} {
	signals := make(chan struct{}, 1)
	for _, source := range sources {
		go func() {
			for {
				select {
				case <-ctx.Done():
					return
				case <-source:
					select {
					case signals <- struct{}{}:
					default:
					}
				}
			}
		}()
	}
	return signals
}

// actionBoxes is every group's boxes, with when each one's last exec started.
func (s *OperatorService) actionBoxes(ctx context.Context) (map[boxKey]*operator_action_servicepb.ActionBox, error) {
	groups := slices.Sorted(maps.Keys(s.boxes))
	starts, err := s.store.LastExecutionStarts(ctx, groups, string(contract.Exec))
	if err != nil {
		return nil, err
	}
	views := map[boxKey]*operator_action_servicepb.ActionBox{}
	for _, group := range groups {
		boxes, err := s.boxes[group].Boxes(ctx)
		if err != nil {
			return nil, fmt.Errorf("listing the boxes of sandbox group %s: %w", group, err)
		}
		for _, box := range boxes {
			view := actionBoxView(group, box)
			if started, ran := starts[store.NamedStart{Group: group, IdentityUID: box.Caller.UID, Name: box.Name}]; ran {
				view.LastExecStartedAt = timestamppb.New(started)
			}
			views[boxKey{group: group, callerUID: box.Caller.UID, name: box.Name}] = view
		}
	}
	return views, nil
}

// sortedBoxKeys orders boxes by group, caller name, caller UID and name, so the opening reads in a stable order.
func sortedBoxKeys(boxes map[boxKey]*operator_action_servicepb.ActionBox) []boxKey {
	return slices.SortedFunc(maps.Keys(boxes), func(a, b boxKey) int {
		return cmp.Or(
			cmp.Compare(a.group, b.group),
			cmp.Compare(boxes[a].GetKey().GetCaller().GetName(), boxes[b].GetKey().GetCaller().GetName()),
			cmp.Compare(a.callerUID, b.callerUID),
			cmp.Compare(a.name, b.name),
		)
	})
}

// DisposeActionBox disposes of the box as its caller would.
func (s *OperatorService) DisposeActionBox(ctx context.Context, request *operator_action_servicepb.DisposeActionBoxRequest) (*operator_action_servicepb.DisposeActionBoxResponse, error) {
	key := request.GetBox()
	caller := key.GetCaller()
	if caller.GetName() == "" || caller.GetUid() == "" || key.GetName() == "" {
		return nil, invalidRequest("a box is named by its caller's name and UID and its own name")
	}
	inventory, runs := s.boxes[key.GetGroup()]
	if !runs {
		return nil, status.Errorf(codes.NotFound, "no sandbox Action group %q", key.GetGroup())
	}
	disposed, err := inventory.Dispose(ctx, sandbox.Identity{Name: caller.GetName(), UID: caller.GetUid()}, key.GetName())
	if foreign := (*sandbox.ForeignError)(nil); errors.As(err, &foreign) {
		return nil, status.Error(codes.FailedPrecondition, err.Error())
	}
	if err != nil {
		return nil, err
	}
	return &operator_action_servicepb.DisposeActionBoxResponse{Disposed: disposed}, nil
}

func actionBoxView(group string, box sandbox.Box) *operator_action_servicepb.ActionBox {
	view := &operator_action_servicepb.ActionBox{
		Key: &operator_action_servicepb.ActionBoxKey{
			Group: group, Caller: &identitypb.Identity{Name: box.Caller.Name, Uid: box.Caller.UID}, Name: box.Name,
		},
		Template: box.Template, Phase: box.Phase, Reason: box.Reason, Message: box.Message,
		CreatedAt: timestamp(box.CreatedAt), NodeName: box.NodeName,
	}
	for _, condition := range box.Conditions {
		view.Conditions = append(view.Conditions, &operator_action_servicepb.ActionBoxCondition{
			Type: condition.Type, Status: condition.Status, Reason: condition.Reason, Message: condition.Message,
			LastTransitionTime: timestamp(condition.LastTransitionTime),
		})
	}
	return view
}
