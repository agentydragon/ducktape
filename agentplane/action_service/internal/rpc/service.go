// Package rpc serves the Action Service's request RPCs over its store and its catalog: `ActionService`'s submission,
// reads and watches of requests and their events, a caller's cancellation, the reads and watch of the ActionGroups and
// the Action policy over the policy index, `OperatorActionService`'s Decisions and MCP server linkages, and
// `WebPushService`'s subscriptions of an operator's browsers.
//
// A Gate admits every call before it runs (agentplane/docs/grpc_services.md). The credentials pick the principal, as
// action_service.proto says: a workload Identity that a live PolicyBinding names submits, reads and cancels its own
// requests, a service reader reads every caller's, and an operator reads every caller's, decides them, links the
// MCP servers and keeps its own push subscriptions.
package rpc

import (
	"context"
	"errors"
	"time"

	"buf.build/go/protovalidate"
	"github.com/agentydragon/ducktape/agentplane/action_service/api/action_servicepb"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/admission/catalog"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/admission/grpcgate"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/admission/informer"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/store"
	"github.com/agentydragon/ducktape/agentplane/canonicaluuid"
	"github.com/agentydragon/ducktape/agentplane/postgres/wakeups"
	"github.com/google/uuid"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"
)

const (
	// maxListLimit bounds a page of ListActionRequests and of ListActionRequestEvents.
	maxListLimit = 128
	// defaultListLimit is the page of ListActionRequests without a limit.
	defaultListLimit = 50
	// defaultHistoryLimit and maxHistoryLimit bound a page of ListActionRequestHistory.
	defaultHistoryLimit = 50
	maxHistoryLimit     = 100
)

// Service is the ActionService server.
type Service struct {
	WatchWriteTimeout time.Duration
	action_servicepb.UnimplementedActionServiceServer
	store *store.Store
	// updates wakes a watch on each commit to a request.
	updates *wakeups.Hub
	catalog *catalog.Catalog
	// gate admitted each call; a watch asks it again before every frame.
	gate *grpcgate.Gate
	// policy is the policy index admission resolves bindings from.
	policy      *informer.Index
	submissions Submissions
}

func NewService(
	requests *store.Store, updates *wakeups.Hub, groups *catalog.Catalog, gate *grpcgate.Gate, policy *informer.Index, submissions Submissions,
) *Service {
	return &Service{store: requests, updates: updates, catalog: groups, gate: gate, policy: policy, submissions: submissions}
}

func parseRequestID(value string) (uuid.UUID, error) {
	id, err := canonicaluuid.Parse(value)
	if err != nil {
		return uuid.Nil, invalidRequest("request_id must be a UUID")
	}
	return id, nil
}

// limit reads an optional page size, which must be 1 to most.
func limit(field string, value *int32, most int) (*int, error) {
	if value == nil {
		return nil, nil
	}
	if *value < 1 || int(*value) > most {
		return nil, invalidRequest("%s must be 1 to %d", field, most)
	}
	bound := int(*value)
	return &bound, nil
}

// instant reads an optional end of a time window; nil leaves that end open.
func instant(field string, value *timestamppb.Timestamp) (*time.Time, error) {
	if value == nil {
		return nil, nil
	}
	if err := value.CheckValid(); err != nil {
		return nil, invalidRequest("%s: %v", field, err)
	}
	at := value.AsTime()
	return &at, nil
}

func (s *Service) ListActionRequests(ctx context.Context, request *action_servicepb.ListActionRequestsRequest) (*action_servicepb.ListActionRequestsResponse, error) {
	states, err := requestedStates(request.GetState())
	if err != nil {
		return nil, err
	}
	filter := store.ListFilter{States: states, IdempotencyKey: request.IdempotencyKey, Limit: defaultListLimit, Cursor: request.Cursor}
	bound, err := limit("limit", request.Limit, maxListLimit)
	if err != nil {
		return nil, err
	}
	if bound != nil {
		filter.Limit = *bound
	}
	if request.AfterId != nil {
		after, err := canonicaluuid.Parse(*request.AfterId)
		if err != nil {
			return nil, invalidRequest("after_id must be a UUID")
		}
		filter.AfterID = &after
	}
	requests, next, err := s.store.List(ctx, grpcgate.Admitted(ctx).Principal, filter)
	if err != nil {
		return nil, err
	}
	views, err := requestViews(requests)
	if err != nil {
		return nil, err
	}
	return &action_servicepb.ListActionRequestsResponse{ActionRequests: views, NextCursor: next}, nil
}

func (s *Service) QueryActionRequests(ctx context.Context, request *action_servicepb.QueryActionRequestsRequest) (*action_servicepb.QueryActionRequestsResponse, error) {
	var violations *protovalidate.ValidationError
	if err := protovalidate.Validate(request); errors.As(err, &violations) {
		return nil, invalidRequest("%v", violations)
	} else if err != nil {
		return nil, err
	}
	mask, err := fieldMask(request.GetFieldMask(), &action_servicepb.ActionRequest{}, "id")
	if err != nil {
		return nil, err
	}
	states, err := requestedStates(request.GetStates())
	if err != nil {
		return nil, err
	}
	filter := store.ListFilter{
		States: states, IdempotencyKey: request.IdempotencyKey, CallerIdentityUIDs: request.CallerIdentityUids,
		Group: request.Group, Name: request.Name, Limit: defaultListLimit,
	}
	if request.Limit != nil {
		filter.Limit = int(*request.Limit)
	}
	switch page := request.Page.(type) {
	case *action_servicepb.QueryActionRequestsRequest_Cursor:
		filter.Cursor = &page.Cursor
	case *action_servicepb.QueryActionRequestsRequest_AfterId:
		after, err := canonicaluuid.Parse(page.AfterId)
		if err != nil {
			return nil, invalidRequest("after_id: %v", err)
		}
		filter.AfterID = &after
	}
	if filter.CreatedSince, err = instant("created_since", request.CreatedSince); err != nil {
		return nil, err
	}
	if filter.CreatedBefore, err = instant("created_before", request.CreatedBefore); err != nil {
		return nil, err
	}
	requests, next, err := s.store.List(ctx, grpcgate.Admitted(ctx).Principal, filter)
	if err != nil {
		return nil, err
	}
	views, err := requestViews(requests)
	if err != nil {
		return nil, err
	}
	if mask != nil {
		for _, view := range views {
			mask.Filter(view)
		}
	}
	return &action_servicepb.QueryActionRequestsResponse{ActionRequests: views, NextCursor: next}, nil
}

func (s *Service) ListActionRequestHistory(ctx context.Context, request *action_servicepb.ListActionRequestHistoryRequest) (*action_servicepb.ListActionRequestHistoryResponse, error) {
	page := store.HistoryPage{
		Limit: defaultHistoryLimit, Cursor: request.Cursor,
		// Requests a policy allowed are included unless the caller says otherwise.
		ExcludeAutoAllowed: request.IncludeAutoAllowed != nil && !*request.IncludeAutoAllowed,
	}
	bound, err := limit("limit", request.Limit, maxHistoryLimit)
	if err != nil {
		return nil, err
	}
	if bound != nil {
		page.Limit = *bound
	}
	requests, next, err := s.store.History(ctx, grpcgate.Admitted(ctx).Principal, page)
	if err != nil {
		return nil, err
	}
	views, err := requestViews(requests)
	if err != nil {
		return nil, err
	}
	return &action_servicepb.ListActionRequestHistoryResponse{ActionRequests: views, NextCursor: next}, nil
}

func (s *Service) GetActionRequest(ctx context.Context, request *action_servicepb.GetActionRequestRequest) (*action_servicepb.GetActionRequestResponse, error) {
	id, err := parseRequestID(request.GetRequestId())
	if err != nil {
		return nil, err
	}
	found, err := s.store.Get(ctx, id, grpcgate.Admitted(ctx).Principal)
	if err != nil {
		return nil, err
	}
	view, err := requestView(found)
	if err != nil {
		return nil, err
	}
	return &action_servicepb.GetActionRequestResponse{ActionRequest: view}, nil
}

func (s *Service) ListActionRequestEvents(ctx context.Context, request *action_servicepb.ListActionRequestEventsRequest) (*action_servicepb.ListActionRequestEventsResponse, error) {
	id, err := parseRequestID(request.GetRequestId())
	if err != nil {
		return nil, err
	}
	if request.GetAfterSequence() < 0 {
		return nil, invalidRequest("after_sequence must not be negative")
	}
	filter := store.EventsFilter{AfterSequence: request.GetAfterSequence()}
	if filter.Limit, err = limit("limit", request.Limit, maxListLimit); err != nil {
		return nil, err
	}
	events, err := s.store.Events(ctx, id, grpcgate.Admitted(ctx).Principal, filter)
	if err != nil {
		return nil, err
	}
	views := make([]*action_servicepb.ActionEvent, len(events))
	for i, event := range events {
		if views[i], err = eventView(event); err != nil {
			return nil, err
		}
	}
	return &action_servicepb.ListActionRequestEventsResponse{Events: views}, nil
}

func (s *Service) CancelActionRequest(ctx context.Context, request *action_servicepb.CancelActionRequestRequest) (*action_servicepb.CancelActionRequestResponse, error) {
	id, err := parseRequestID(request.GetRequestId())
	if err != nil {
		return nil, err
	}
	var owner store.Owner
	switch principal := grpcgate.Admitted(ctx).Principal.(type) {
	case store.Owner:
		owner = principal
	case store.OperatorPrincipal:
		return nil, status.Error(codes.PermissionDenied, "an operator cannot cancel a request")
	default:
		// A service reader changes nothing, so it finds no request of its own to cancel.
		return nil, store.ErrNotFound
	}
	result, err := s.store.Cancel(ctx, id, owner)
	if err != nil {
		return nil, err
	}
	outcome, err := lookup(cancellationOutcomes, "cancellation outcome", result.Outcome)
	if err != nil {
		return nil, err
	}
	view, err := requestView(result.Request)
	if err != nil {
		return nil, err
	}
	return &action_servicepb.CancelActionRequestResponse{Outcome: outcome, ActionRequest: view}, nil
}
