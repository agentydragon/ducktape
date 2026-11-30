package dispatcher

import (
	"context"
	"errors"
	"time"

	"github.com/agentydragon/ducktape/agentplane/grpc/streaming"
	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"
	"github.com/agentydragon/ducktape/agentplane/session_dispatcher/dispatcher/api/session/dispatchstate"
	dispatcherpb "github.com/agentydragon/ducktape/agentplane/session_dispatcher/dispatcher/api/session/session_dispatcherpb"
	"github.com/agentydragon/ducktape/agentplane/session_dispatcher/internal/store"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/emptypb"
	"google.golang.org/protobuf/types/known/timestamppb"
)

const mailboxReadPage = 100

func describeMailbox(mailbox *store.Mailbox) *dispatcherpb.Mailbox {
	return &dispatcherpb.Mailbox{
		SessionId: mailbox.SessionID, MailboxId: mailbox.ID.String(),
		LastCursor: mailbox.LastCursor, Acknowledged: mailbox.Acknowledged, Covered: mailbox.Covered,
	}
}

func describeMailboxEntry(entry *store.MailboxEntry) (*dispatcherpb.MailboxEntry, error) {
	described := &dispatcherpb.MailboxEntry{Cursor: entry.Cursor, CreatedAt: timestamppb.New(entry.CreatedAt)}
	switch content := entry.Content.(type) {
	case store.MailboxEvent:
		described.Content = &dispatcherpb.MailboxEntry_Event{Event: &dispatcherpb.MailboxEvent{
			Provider: content.Provider, SourceEventKey: content.SourceEventKey,
			SubscriptionIds: content.SubscriptionIDs, Payload: content.Payload,
		}}
	case store.MailboxMessage:
		described.Content = &dispatcherpb.MailboxEntry_Message{Message: &dispatcherpb.MailboxMessage{
			MessageId:      content.ID.String(),
			Sender:         &identitypb.Identity{Name: content.SenderIdentityName, Uid: content.SenderIdentityUID},
			SenderSandbox:  content.SenderSandbox,
			IdempotencyKey: content.IdempotencyKey, Body: content.Body, FromSession: content.FromSession,
		}}
	default:
		return nil, errors.New("mailbox entry has unknown content")
	}
	return described, nil
}

func (s *Service) ReadMailbox(ctx context.Context, request *dispatcherpb.ReadMailboxRequest) (*dispatcherpb.ReadMailboxResponse, error) {
	if err := required(request.GetSessionId()); err != nil {
		return nil, err
	}
	limit := request.GetLimit()
	if limit == 0 {
		limit = 50
	}
	if limit > mailboxReadPage || request.GetAfterCursor() < 0 {
		return nil, status.Error(codes.InvalidArgument, "limit must be 1-100 and after_cursor nonnegative")
	}
	caller, err := s.caller(ctx)
	if err != nil {
		return nil, err
	}
	mailbox, entries, err := s.Store.MailboxEntriesAfter(ctx, request.GetSessionId(), request.GetAfterCursor(), int(limit), caller)
	if err != nil {
		return nil, apiError(err)
	}
	response := &dispatcherpb.ReadMailboxResponse{Mailbox: describeMailbox(mailbox)}
	for _, entry := range entries {
		described, err := describeMailboxEntry(entry)
		if err != nil {
			return nil, apiError(err)
		}
		response.Entries = append(response.Entries, described)
	}
	return response, nil
}

func (s *Service) AcknowledgeMailbox(ctx context.Context, request *dispatcherpb.AcknowledgeMailboxRequest) (*dispatcherpb.AcknowledgeMailboxResponse, error) {
	if err := required(request.GetSessionId()); err != nil {
		return nil, err
	}
	if request.GetThroughCursor() < 0 {
		return nil, status.Error(codes.InvalidArgument, "through_cursor must be nonnegative")
	}
	caller, err := s.caller(ctx)
	if err != nil {
		return nil, err
	}
	mailbox, err := s.Store.AcknowledgeMailbox(ctx, request.GetSessionId(), request.GetThroughCursor(), caller)
	if err != nil {
		return nil, apiError(err)
	}
	return &dispatcherpb.AcknowledgeMailboxResponse{Mailbox: describeMailbox(mailbox)}, nil
}

func (s *Service) AppendMailboxEvent(ctx context.Context, request *dispatcherpb.AppendMailboxEventRequest) (*dispatcherpb.AppendMailboxEventResponse, error) {
	event := request.GetEvent()
	if err := required(request.GetSessionId(), event.GetProvider(), event.GetSourceEventKey()); err != nil {
		return nil, err
	}
	caller, err := s.caller(ctx)
	if err != nil {
		return nil, err
	}
	entry, err := s.Store.AppendMailboxEvent(ctx, request.GetSessionId(), store.MailboxEvent{
		Provider: event.GetProvider(), SourceEventKey: event.GetSourceEventKey(),
		SubscriptionIDs: event.GetSubscriptionIds(), Payload: event.GetPayload(),
	}, caller)
	if err != nil {
		return nil, apiError(err)
	}
	described, err := describeMailboxEntry(entry)
	if err != nil {
		return nil, apiError(err)
	}
	return &dispatcherpb.AppendMailboxEventResponse{Entry: described}, nil
}

func (s *Service) AppendMailboxMessage(ctx context.Context, request *dispatcherpb.AppendMailboxMessageRequest) (*dispatcherpb.AppendMailboxMessageResponse, error) {
	message := request.GetMessage()
	if err := required(request.GetSessionId(), message.GetSender().GetName(), message.GetSender().GetUid(),
		message.GetSenderSandbox(), message.GetIdempotencyKey()); err != nil {
		return nil, err
	}
	caller, err := s.caller(ctx)
	if err != nil {
		return nil, err
	}
	entry, err := s.Store.AppendMailboxMessage(ctx, request.GetSessionId(), store.MailboxMessage{
		SenderIdentityName: message.GetSender().GetName(), SenderIdentityUID: message.GetSender().GetUid(),
		SenderSandbox: message.GetSenderSandbox(), IdempotencyKey: message.GetIdempotencyKey(),
		Body: message.GetBody(), FromSession: message.FromSession,
	}, s.MailboxLimits, caller)
	if err != nil {
		return nil, apiError(err)
	}
	described, err := describeMailboxEntry(entry)
	if err != nil {
		return nil, apiError(err)
	}
	return &dispatcherpb.AppendMailboxMessageResponse{Entry: described}, nil
}

func (s *Service) WatchMailbox(request *dispatcherpb.WatchMailboxRequest, stream grpc.ServerStreamingServer[dispatcherpb.WatchMailboxResponse]) error {
	ctx := stream.Context()
	if err := required(request.GetSessionId()); err != nil {
		return err
	}
	if request.GetAfterCursor() < 0 {
		return status.Error(codes.InvalidArgument, "after_cursor must be nonnegative")
	}
	caller, err := s.caller(ctx)
	if err != nil {
		return err
	}
	if s.Hub == nil {
		return status.Error(codes.Unavailable, "mailbox watch listener unavailable")
	}
	if s.WatchLease <= 0 {
		return status.Error(codes.Internal, "watch lease must be positive")
	}
	// Subscribe before reading so a commit cannot fall between the read and subscription.
	changed, unsubscribe, err := s.Hub.SubscribeKey(store.MailboxNotifyChannel, request.GetSessionId())
	if err != nil {
		return status.Error(codes.Unavailable, "mailbox watch listener unavailable")
	}
	defer unsubscribe()
	leaseCtx, endLease := context.WithTimeout(ctx, s.WatchLease)
	defer endLease()
	last := request.GetAfterCursor()
	send := func(sendCtx context.Context, frame *dispatcherpb.WatchMailboxResponse) error {
		err := streaming.SendWithin(sendCtx, watchWriteTimeout, stream.Send, frame)
		if errors.Is(err, streaming.ErrSendTimeout) {
			return status.Error(codes.DeadlineExceeded, "mailbox watch write deadline expired")
		}
		return err
	}
	caughtUp := false
	for {
		if s.Hub.Connected() {
			_, entries, err := s.Store.MailboxEntriesAfter(leaseCtx, request.GetSessionId(), last, mailboxReadPage, caller)
			if err != nil {
				return watchEnd(ctx, leaseCtx, apiError(err))
			}
			for _, entry := range entries {
				described, err := describeMailboxEntry(entry)
				if err != nil {
					return apiError(err)
				}
				last = entry.Cursor
				if err := send(leaseCtx, &dispatcherpb.WatchMailboxResponse{Frame: &dispatcherpb.WatchMailboxResponse_Entry{Entry: described}}); err != nil {
					return watchEnd(ctx, leaseCtx, err)
				}
			}
			if len(entries) > 0 {
				caughtUp = false
				continue
			}
			if !caughtUp {
				if err := send(leaseCtx, &dispatcherpb.WatchMailboxResponse{Frame: &dispatcherpb.WatchMailboxResponse_CaughtUp{CaughtUp: &dispatcherpb.CaughtUp{}}}); err != nil {
					return watchEnd(ctx, leaseCtx, err)
				}
				caughtUp = true
			}
		}
		select {
		case <-leaseCtx.Done():
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return send(ctx, &dispatcherpb.WatchMailboxResponse{Frame: &dispatcherpb.WatchMailboxResponse_ReconnectRequired{ReconnectRequired: &emptypb.Empty{}}})
		case <-changed:
		}
	}
}

func describeMailboxStatus(status *store.MailboxStatus) *dispatcherpb.MailboxStatus {
	described := &dispatcherpb.MailboxStatus{
		Mailbox: describeMailbox(status.Mailbox), UnannouncedCount: status.Unannounced,
		UnacknowledgedCount: status.Unacknowledged,
	}
	if status.NoticeDueAt != nil {
		described.NoticeDueAt = timestamppb.New(*status.NoticeDueAt)
	}
	if notice := status.LatestNotice; notice != nil {
		described.LatestNotice = &dispatcherpb.MailboxNotice{
			CommandId: notice.CommandID, ThroughCursor: notice.ThroughCursor,
			State: dispatchstate.NormalizeDeliveryState(dispatcherpb.DeliveryState(notice.State)), Reason: notice.Reason,
		}
	}
	switch status.Wait {
	case store.NoticeWaitNone:
		described.Wait = dispatcherpb.MailboxNoticeWait_MAILBOX_NOTICE_WAIT_NONE
	case store.NoticeWaitDebounce:
		described.Wait = dispatcherpb.MailboxNoticeWait_MAILBOX_NOTICE_WAIT_DEBOUNCE
	case store.NoticeWaitNoticeInFlight:
		described.Wait = dispatcherpb.MailboxNoticeWait_MAILBOX_NOTICE_WAIT_NOTICE_IN_FLIGHT
	case store.NoticeWaitDue:
		described.Wait = dispatcherpb.MailboxNoticeWait_MAILBOX_NOTICE_WAIT_DUE
	}
	return described
}

// WatchMailboxStatus sends the mailbox's status, then again whenever an entry, acknowledgement or
// notice command changes it.
func (s *Service) WatchMailboxStatus(request *dispatcherpb.WatchMailboxStatusRequest, stream grpc.ServerStreamingServer[dispatcherpb.WatchMailboxStatusResponse]) error {
	ctx := stream.Context()
	if err := required(request.GetSessionId()); err != nil {
		return err
	}
	caller, err := s.caller(ctx)
	if err != nil {
		return err
	}
	if s.Hub == nil {
		return status.Error(codes.Unavailable, "mailbox watch listener unavailable")
	}
	if s.WatchLease <= 0 {
		return status.Error(codes.Internal, "watch lease must be positive")
	}
	// Subscribe before reading so a commit cannot fall between the read and subscription.
	mailboxChanged, unsubscribeMailbox, err := s.Hub.SubscribeKey(store.MailboxNotifyChannel, request.GetSessionId())
	if err != nil {
		return status.Error(codes.Unavailable, "mailbox watch listener unavailable")
	}
	defer unsubscribeMailbox()
	commandChanged, unsubscribeCommand, err := s.Hub.SubscribeKey(store.NotifyChannel, request.GetSessionId())
	if err != nil {
		return status.Error(codes.Unavailable, "mailbox watch listener unavailable")
	}
	defer unsubscribeCommand()
	leaseCtx, endLease := context.WithTimeout(ctx, s.WatchLease)
	defer endLease()
	var last *dispatcherpb.MailboxStatus
	for {
		if s.Hub.Connected() {
			current, err := s.Store.GetMailboxStatus(leaseCtx, request.GetSessionId(), time.Now(), s.MailboxNoticeDebounce, caller)
			if err != nil {
				return watchEnd(ctx, leaseCtx, apiError(err))
			}
			described := describeMailboxStatus(current)
			if last == nil || !proto.Equal(last, described) {
				last = described
				err := streaming.SendWithin(leaseCtx, watchWriteTimeout, stream.Send, &dispatcherpb.WatchMailboxStatusResponse{
					Frame: &dispatcherpb.WatchMailboxStatusResponse_Status{Status: described},
				})
				if errors.Is(err, streaming.ErrSendTimeout) {
					return status.Error(codes.DeadlineExceeded, "mailbox watch write deadline expired")
				}
				if err != nil {
					return watchEnd(ctx, leaseCtx, err)
				}
			}
		}
		select {
		case <-leaseCtx.Done():
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return streaming.SendWithin(ctx, watchWriteTimeout, stream.Send, &dispatcherpb.WatchMailboxStatusResponse{
				Frame: &dispatcherpb.WatchMailboxStatusResponse_ReconnectRequired{ReconnectRequired: &emptypb.Empty{}},
			})
		case <-mailboxChanged:
		case <-commandChanged:
		}
	}
}
