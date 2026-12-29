package dispatcher

import (
	"context"
	"errors"
	"time"

	"github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/api/dispatchstate"
	dispatcherpb "github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/api/session_dispatcherpb"
	"github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/internal/store"
	"github.com/agentydragon/ducktape/agentplane/grpc/rpcerror"
	"github.com/agentydragon/ducktape/agentplane/grpc/streaming"
	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	"github.com/agentydragon/ducktape/agentplane/policy/client/inboxaccess"
	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"
	"github.com/google/uuid"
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
			MessageId:             content.ID.String(),
			Sender:                &identitypb.Identity{Name: content.SenderIdentityName, Uid: content.SenderIdentityUID},
			SenderEnvironmentName: content.SenderEnvironmentName, SenderEnvironmentUid: content.SenderEnvironmentUID,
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
	if event.GetProvider() == "sessions" {
		return nil, status.Error(codes.PermissionDenied, "only the Dispatcher can publish Session snapshots")
	}
	entry, err := s.Store.AppendMailboxEvent(ctx, request.GetSessionId(), store.MailboxEvent{
		Provider: event.GetProvider(), SourceEventKey: event.GetSourceEventKey(),
		SubscriptionIDs: event.GetSubscriptionIds(), Payload: event.GetPayload(),
	}, caller)
	if err != nil {
		return nil, mailboxAppendError(err)
	}
	described, err := describeMailboxEntry(entry)
	if err != nil {
		return nil, apiError(err)
	}
	return &dispatcherpb.AppendMailboxEventResponse{Entry: described}, nil
}

func mailboxAppendError(err error) error {
	base := apiError(err)
	if !errors.Is(err, store.ErrSessionClosed) {
		return base
	}
	detailed, detailErr := status.Convert(base).WithDetails(&dispatcherpb.MailboxAppendRefusal{Reason: dispatcherpb.MailboxAppendRefusal_REASON_SESSION_CLOSED})
	if detailErr != nil {
		return base
	}
	return detailed.Err()
}

func (s *Service) AppendMailboxMessage(ctx context.Context, request *dispatcherpb.AppendMailboxMessageRequest) (*dispatcherpb.AppendMailboxMessageResponse, error) {
	message := request.GetMessage()
	if err := required(request.GetSessionId(), message.GetIdempotencyKey()); err != nil {
		return nil, err
	}
	caller, err := s.messageCaller(ctx)
	if err != nil {
		return nil, err
	}
	var entry *store.MailboxEntry
	if identity, ok := caller.(store.IdentityCaller); ok {
		entry, err = s.appendIdentityMessage(ctx, identity.Identity, request)
	} else {
		entry, err = s.appendServiceMessage(ctx, caller, request)
	}
	if errors.Is(err, store.ErrNotFound) || status.Code(err) == codes.NotFound {
		// Use one message for missing Sessions and stale recipient placements.
		return nil, status.Error(codes.NotFound, "message recipient could not be resolved; check the Session ID and confirm that it belongs to the recipient's current Environment")
	}
	if err != nil {
		return nil, apiError(err)
	}
	described, err := describeMailboxEntry(entry)
	if err != nil {
		return nil, apiError(err)
	}
	return &dispatcherpb.AppendMailboxMessageResponse{Entry: described}, nil
}

// During a rolling update discovery can precede the caller-only profile restriction.
// The Action Service must never send or inspect messages under its own service authority.
func (s *Service) messageCaller(ctx context.Context) (store.Caller, error) {
	caller, err := s.caller(ctx)
	if service, ok := caller.(store.ServiceCaller); ok && service.SPIFFEID == peertls.ActionsURI {
		return nil, status.Error(codes.PermissionDenied, "message Actions require caller Identity delegation")
	}
	return caller, err
}

// appendServiceMessage appends for a Dispatcher service that names its already verified sender.
func (s *Service) appendServiceMessage(ctx context.Context, caller store.Caller, request *dispatcherpb.AppendMailboxMessageRequest) (*store.MailboxEntry, error) {
	message := request.GetMessage()
	if message.GetSender().GetUid() == "" || (message.GetSenderEnvironmentUid() == "" && message.GetSenderEnvironmentName() == "") {
		return nil, status.Error(codes.InvalidArgument, "sender Identity UID and Environment required")
	}
	return s.Store.AppendMailboxMessageWithLookup(ctx, request.GetSessionId(), store.MailboxMessage{
		SenderIdentityName: message.GetSender().GetName(), SenderIdentityUID: message.GetSender().GetUid(),
		SenderEnvironmentName: message.GetSenderEnvironmentName(), SenderEnvironmentUID: message.GetSenderEnvironmentUid(), IdempotencyKey: message.GetIdempotencyKey(),
		Body: message.GetBody(), FromSession: message.FromSession,
	}, s.MailboxLimits, caller, func() (string, string, error) {
		return s.senderLabels(message)
	})
}

// senderLabels runs under the mailbox lock, after receipt lookup. Use only
// local UID indexes. The admitted service vouches for the sender, not the labels.
func (s *Service) senderLabels(message *dispatcherpb.MailboxMessage) (string, string, error) {
	sender := message.GetSender()
	if s.LookupSenderIdentity == nil {
		return "", "", status.Error(codes.Unavailable, "sender Identity view unavailable")
	}
	id, found, err := s.LookupSenderIdentity(sender.GetUid())
	if err != nil {
		return "", "", status.Error(codes.Unavailable, "sender Identity view unavailable")
	}
	if !found || id.UID != sender.GetUid() || id.Name == "" || (sender.GetName() != "" && sender.GetName() != id.Name) {
		return "", "", status.Error(codes.FailedPrecondition, "sender Identity does not match")
	}
	uid, name := message.GetSenderEnvironmentUid(), message.GetSenderEnvironmentName()
	if uid == "" {
		// Older services supplied only this historical label. Never turn it into a UID.
		return id.Name, name, nil
	}
	if s.LookupSenderEnvironment == nil {
		return "", "", status.Error(codes.Unavailable, "sender Environment view unavailable")
	}
	label, found, err := s.LookupSenderEnvironment(uid)
	if err != nil {
		return "", "", status.Error(codes.Unavailable, "sender Environment view unavailable")
	}
	if !found || label == "" || (name != "" && label != name) {
		return "", "", status.Error(codes.FailedPrecondition, "sender Environment does not match")
	}
	return id.Name, label, nil
}

// Both direct and delegated senders use the same recipient policy. Only a direct
// workload credential attests the Environment from which a message was sent.
func (s *Service) appendIdentityMessage(ctx context.Context, senderIdentity *identitypb.Identity, request *dispatcherpb.AppendMailboxMessageRequest) (*store.MailboxEntry, error) {
	message := request.GetMessage()
	if message.GetSender() != nil || message.GetSenderEnvironmentName() != "" || message.GetSenderEnvironmentUid() != "" {
		return nil, status.Error(codes.InvalidArgument, "an Identity caller does not name its sender")
	}
	admitted, err := auth.Admitted(ctx)
	if err != nil {
		return nil, err
	}
	var name, uid string
	if direct, ok := admitted.(auth.IdentityAdmission); ok {
		owner := direct.Caller.Workload.Environment
		name, uid = owner.Name, owner.UID
		if uid == "" {
			return nil, status.Error(codes.PermissionDenied, "sender is not an Environment workload")
		}
		if name == "" && s.LookupSenderEnvironment != nil {
			name, _, err = s.LookupSenderEnvironment(uid)
			if err != nil {
				return nil, status.Error(codes.Unavailable, "sender Environment view unavailable")
			}
		}
	}
	session, err := s.Store.GetSession(ctx, request.GetSessionId())
	if err != nil {
		return nil, err
	}
	if !store.SameIdentity(session.ExecutionIdentity, senderIdentity) {
		if err := s.authorizeSend(ctx, senderIdentity, session); err != nil {
			return nil, err
		}
	}
	return s.Store.AppendMailboxMessage(ctx, request.GetSessionId(), store.MailboxMessage{
		SenderIdentityName: senderIdentity.GetName(), SenderIdentityUID: senderIdentity.GetUid(),
		SenderEnvironmentName: name, SenderEnvironmentUID: uid, IdempotencyKey: message.GetIdempotencyKey(),
		Body: message.GetBody(), FromSession: message.FromSession,
	}, s.MailboxLimits, store.ServiceCaller{SPIFFEID: peertls.SessionsURI})
}

// authorizeSend checks the sender's grant against the Session's Environment as it is now.
func (s *Service) authorizeSend(ctx context.Context, sender *identitypb.Identity, session *store.Session) error {
	if s.SendRules == nil || s.PolicyReady == nil {
		return status.Error(codes.Unavailable, "message grants are unavailable")
	}
	if err := s.PolicyReady(); err != nil {
		return rpcerror.Fail(ctx, codes.Unavailable, "message grants are unavailable", err)
	}
	environmentReader, ok := s.Environments.(EnvironmentReader)
	if !ok {
		return status.Error(codes.Unavailable, "environment reader unavailable")
	}
	snapshot, err := s.environment(ctx, session.EnvironmentUID)
	if err != nil {
		return err
	}
	environment, found, err := environmentReader.GetEnvironment(ctx, snapshot)
	if err != nil {
		return rpcerror.Fail(ctx, codes.Unavailable, "environment unavailable", err)
	}
	if !found || snapshot.Name != session.EnvironmentName || environment.GetName() != snapshot.Name || environment.GetUid() != session.EnvironmentUID {
		return store.ErrNotFound
	}
	grantee := identityKey(sender)
	recipient := inboxaccess.Recipient{
		Name: environment.GetName(), UID: environment.GetUid(), InboxTags: environment.GetConfiguration().GetInboxTags(),
	}
	if !inboxaccess.Permits(s.SendRules, grantee, recipient) {
		return status.Error(codes.PermissionDenied, "caller may not message this Session")
	}
	return nil
}

func (s *Service) FollowMailbox(request *dispatcherpb.FollowMailboxRequest, stream grpc.ServerStreamingServer[dispatcherpb.FollowMailboxResponse]) error {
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
		return rpcerror.Fail(ctx, codes.Unavailable, "mailbox watch listener unavailable", err)
	}
	defer unsubscribe()
	leaseCtx, endLease := context.WithTimeout(ctx, s.WatchLease)
	defer endLease()
	last := request.GetAfterCursor()
	send := func(sendCtx context.Context, frame *dispatcherpb.FollowMailboxResponse) error {
		err := streaming.SendWithin(sendCtx, s.watchWriteTimeout(), stream.Send, frame)
		if errors.Is(err, streaming.ErrSendTimeout) {
			return status.Error(codes.DeadlineExceeded, "mailbox watch write deadline expired")
		}
		return err
	}
	caughtUp := false
	for {
		if s.Hub.Connected() {
			mailbox, entries, err := s.Store.MailboxEntriesAfter(leaseCtx, request.GetSessionId(), last, mailboxReadPage, caller)
			if err != nil {
				return watchEnd(ctx, leaseCtx, apiError(err))
			}
			// Only the request's cursor can be ahead: later ones come from entries already read.
			if last > mailbox.LastCursor {
				return status.Errorf(codes.OutOfRange, "after_cursor %d is past the mailbox's last cursor %d", last, mailbox.LastCursor)
			}
			for _, entry := range entries {
				described, err := describeMailboxEntry(entry)
				if err != nil {
					return apiError(err)
				}
				last = entry.Cursor
				if err := send(leaseCtx, &dispatcherpb.FollowMailboxResponse{Frame: &dispatcherpb.FollowMailboxResponse_Entry{Entry: described}}); err != nil {
					return watchEnd(ctx, leaseCtx, err)
				}
			}
			if len(entries) > 0 {
				caughtUp = false
				continue
			}
			if !caughtUp {
				if err := send(leaseCtx, &dispatcherpb.FollowMailboxResponse{Frame: &dispatcherpb.FollowMailboxResponse_CaughtUp{CaughtUp: &dispatcherpb.CaughtUp{}}}); err != nil {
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
			return send(ctx, &dispatcherpb.FollowMailboxResponse{Frame: &dispatcherpb.FollowMailboxResponse_ReconnectRequired{ReconnectRequired: &emptypb.Empty{}}})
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
		return rpcerror.Fail(ctx, codes.Unavailable, "mailbox watch listener unavailable", err)
	}
	defer unsubscribeMailbox()
	commandChanged, unsubscribeCommand, err := s.Hub.SubscribeKey(store.NotifyChannel, request.GetSessionId())
	if err != nil {
		return rpcerror.Fail(ctx, codes.Unavailable, "mailbox watch listener unavailable", err)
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
				err := streaming.SendWithin(leaseCtx, s.watchWriteTimeout(), stream.Send, &dispatcherpb.WatchMailboxStatusResponse{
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
			return streaming.SendWithin(ctx, s.watchWriteTimeout(), stream.Send, &dispatcherpb.WatchMailboxStatusResponse{
				Frame: &dispatcherpb.WatchMailboxStatusResponse_ReconnectRequired{ReconnectRequired: &emptypb.Empty{}},
			})
		case <-mailboxChanged:
		case <-commandChanged:
		}
	}
}

func (s *Service) GetMailboxStatus(ctx context.Context, request *dispatcherpb.GetMailboxStatusRequest) (*dispatcherpb.GetMailboxStatusResponse, error) {
	if err := required(request.GetSessionId()); err != nil {
		return nil, err
	}
	caller, err := s.caller(ctx)
	if err != nil {
		return nil, err
	}
	current, err := s.Store.GetMailboxStatus(ctx, request.GetSessionId(), time.Now(), s.MailboxNoticeDebounce, caller)
	if err != nil {
		return nil, apiError(err)
	}
	return &dispatcherpb.GetMailboxStatusResponse{Status: describeMailboxStatus(current)}, nil
}

func (s *Service) GetMailboxMessage(ctx context.Context, request *dispatcherpb.GetMailboxMessageRequest) (*dispatcherpb.GetMailboxMessageResponse, error) {
	id, err := uuid.Parse(request.GetMessageId())
	if err != nil {
		return nil, status.Error(codes.InvalidArgument, "message_id is not a UUID")
	}
	caller, err := s.messageCaller(ctx)
	if err != nil {
		return nil, err
	}
	sent, err := s.Store.GetSentMailboxMessage(ctx, id, caller)
	if err != nil {
		return nil, apiError(err)
	}
	return &dispatcherpb.GetMailboxMessageResponse{Message: &dispatcherpb.MailboxSentMessage{
		MessageId: sent.ID.String(), SessionId: sent.SessionID, IdempotencyKey: sent.IdempotencyKey,
		AcceptedAt: timestamppb.New(sent.AcceptedAt), Covered: sent.Covered, Acknowledged: sent.Acknowledged,
	}}, nil
}
