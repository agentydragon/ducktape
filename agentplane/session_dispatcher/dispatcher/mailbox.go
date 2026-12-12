package dispatcher

import (
	"context"
	"errors"
	"time"

	"github.com/agentydragon/ducktape/agentplane/environments/reference"
	"github.com/agentydragon/ducktape/agentplane/grpc/streaming"
	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	"github.com/agentydragon/ducktape/agentplane/policy/inboxaccess"
	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"
	"github.com/agentydragon/ducktape/agentplane/session_dispatcher/dispatcher/api/session/dispatchstate"
	dispatcherpb "github.com/agentydragon/ducktape/agentplane/session_dispatcher/dispatcher/api/session/session_dispatcherpb"
	"github.com/agentydragon/ducktape/agentplane/session_dispatcher/internal/store"
	"github.com/google/uuid"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/emptypb"
	"google.golang.org/protobuf/types/known/timestamppb"
	"k8s.io/apimachinery/pkg/types"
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
			MessageId:     content.ID.String(),
			Sender:        &identitypb.Identity{Name: content.SenderIdentityName, Uid: content.SenderIdentityUID},
			SenderSandbox: content.SenderSandbox, SenderSandboxUid: content.SenderSandboxUID,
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
	response, err := s.AppendMailboxEntry(ctx, &dispatcherpb.AppendMailboxEntryRequest{
		SessionId: request.GetSessionId(),
		Content:   &dispatcherpb.AppendMailboxEntryRequest_Event{Event: request.GetEvent()},
	})
	if err != nil {
		return nil, err
	}
	return &dispatcherpb.AppendMailboxEventResponse{Entry: response.GetEntry()}, nil
}

func mailboxAppendError(err error) error {
	base := apiError(err)
	var reason dispatcherpb.MailboxAppendRefusal_Reason
	switch {
	case errors.Is(err, store.ErrSessionClosed):
		reason = dispatcherpb.MailboxAppendRefusal_REASON_SESSION_CLOSED
	case errors.Is(err, store.ErrNoMailbox):
		reason = dispatcherpb.MailboxAppendRefusal_REASON_NO_MAILBOX
	default:
		return base
	}
	detailed, detailErr := status.Convert(base).WithDetails(&dispatcherpb.MailboxAppendRefusal{Reason: reason})
	if detailErr != nil {
		return base
	}
	return detailed.Err()
}

func (s *Service) AppendMailboxMessage(ctx context.Context, request *dispatcherpb.AppendMailboxMessageRequest) (*dispatcherpb.AppendMailboxMessageResponse, error) {
	response, err := s.AppendMailboxEntry(ctx, &dispatcherpb.AppendMailboxEntryRequest{
		SessionId: request.GetSessionId(),
		Content:   &dispatcherpb.AppendMailboxEntryRequest_Message{Message: request.GetMessage()},
	})
	if err != nil {
		return nil, err
	}
	return &dispatcherpb.AppendMailboxMessageResponse{Entry: response.GetEntry()}, nil
}

func (s *Service) AppendMailboxEntry(ctx context.Context, request *dispatcherpb.AppendMailboxEntryRequest) (*dispatcherpb.AppendMailboxEntryResponse, error) {
	if err := required(request.GetSessionId()); err != nil {
		return nil, err
	}
	var entry *store.MailboxEntry
	var err error
	switch content := request.GetContent().(type) {
	case *dispatcherpb.AppendMailboxEntryRequest_Event:
		event := content.Event
		if err := required(event.GetProvider(), event.GetSourceEventKey()); err != nil {
			return nil, err
		}
		caller, callerErr := s.caller(ctx)
		if callerErr != nil {
			return nil, callerErr
		}
		entry, err = s.Store.AppendMailboxEntry(ctx, request.GetSessionId(), store.MailboxEvent{
			Provider: event.GetProvider(), SourceEventKey: event.GetSourceEventKey(),
			SubscriptionIDs: event.GetSubscriptionIds(), Payload: event.GetPayload(),
		}, s.MailboxLimits, caller)
	case *dispatcherpb.AppendMailboxEntryRequest_Message:
		if err := required(content.Message.GetIdempotencyKey()); err != nil {
			return nil, err
		}
		admitted, authErr := auth.Admitted(ctx)
		if authErr != nil {
			return nil, authErr
		}
		if identity, ok := admitted.(auth.IdentityAdmission); ok {
			entry, err = s.appendIdentityMessage(ctx, identity.Caller, request)
		} else {
			entry, err = s.appendServiceMessage(ctx, request)
		}
		if errors.Is(err, store.ErrNotFound) || status.Code(err) == codes.NotFound {
			// Use one message for missing Sessions and stale recipient placements.
			return nil, status.Error(codes.NotFound, "message recipient could not be resolved; check the Session ID and confirm that it belongs to the recipient's current Sandbox")
		}
	default:
		return nil, status.Error(codes.InvalidArgument, "mailbox entry requires an event or message")
	}
	if err != nil {
		return nil, mailboxAppendError(err)
	}
	described, err := describeMailboxEntry(entry)
	if err != nil {
		return nil, apiError(err)
	}
	return &dispatcherpb.AppendMailboxEntryResponse{Entry: described}, nil
}

// appendServiceMessage appends for a Dispatcher service that names its already verified sender.
func (s *Service) appendServiceMessage(ctx context.Context, request *dispatcherpb.AppendMailboxEntryRequest) (*store.MailboxEntry, error) {
	message := request.GetMessage()
	if err := required(message.GetSender().GetName(), message.GetSender().GetUid(), message.GetSenderSandbox()); err != nil {
		return nil, err
	}
	caller, err := s.caller(ctx)
	if err != nil {
		return nil, err
	}
	return s.Store.AppendMailboxEntry(ctx, request.GetSessionId(), store.MailboxMessage{
		SenderIdentityName: message.GetSender().GetName(), SenderIdentityUID: message.GetSender().GetUid(),
		SenderSandbox: message.GetSenderSandbox(), SenderSandboxUID: message.GetSenderSandboxUid(), IdempotencyKey: message.GetIdempotencyKey(),
		Body: message.GetBody(), FromSession: message.FromSession,
	}, s.MailboxLimits, caller)
}

// appendIdentityMessage appends a message its Identity workload sends as itself. The sender and its Sandbox
// come from the credential, never from the request. A Session takes messages from its own Identity without a
// grant, as it could learn the same itself; any other sender needs a `session_inbox_access` rule that allows
// `send_message` to the Session's exact Sandbox. A refused sender cannot tell a missing Session from a
// Sandbox it has no grant for.
func (s *Service) appendIdentityMessage(ctx context.Context, sender auth.IdentityPrincipal, request *dispatcherpb.AppendMailboxEntryRequest) (*store.MailboxEntry, error) {
	message := request.GetMessage()
	if message.GetSender() != nil || message.GetSenderSandbox() != "" || message.GetSenderSandboxUid() != "" {
		return nil, status.Error(codes.InvalidArgument, "an Identity caller does not name its sender")
	}
	owner, ok := sender.Workload.Owner.(auth.ControllerOwner)
	if !ok || owner.APIVersion != reference.SandboxAPIVersion || owner.Kind != reference.SandboxKind || owner.Name == "" {
		return nil, status.Error(codes.PermissionDenied, "sender is not a Sandbox workload")
	}
	session, err := s.Store.GetSession(ctx, request.GetSessionId())
	if err != nil {
		return nil, err
	}
	senderIdentity := &identitypb.Identity{Name: sender.Identity.Name, Uid: string(sender.Identity.UID)}
	if !store.SameIdentity(session.ExecutionIdentity, senderIdentity) {
		if err := s.authorizeSend(ctx, senderIdentity, session); err != nil {
			return nil, err
		}
	}
	return s.Store.AppendMailboxEntry(ctx, request.GetSessionId(), store.MailboxMessage{
		SenderIdentityName: senderIdentity.GetName(), SenderIdentityUID: senderIdentity.GetUid(),
		SenderSandbox: owner.Name, SenderSandboxUID: owner.UID, IdempotencyKey: message.GetIdempotencyKey(),
		Body: message.GetBody(), FromSession: message.FromSession,
	}, s.MailboxLimits, store.ServiceCaller{SPIFFEID: peertls.SessionsURI})
}

// authorizeSend checks the sender's grant against the Session's Sandbox as it is now.
func (s *Service) authorizeSend(ctx context.Context, sender *identitypb.Identity, session *store.Session) error {
	if s.SendRules == nil || s.PolicyReady == nil {
		return status.Error(codes.Unavailable, "message grants are unavailable")
	}
	if err := s.PolicyReady(); err != nil {
		return status.Error(codes.Unavailable, "message grants are unavailable")
	}
	environmentReader, ok := s.Sandboxes.(EnvironmentReader)
	if !ok {
		return status.Error(codes.Unavailable, "sandbox environment reader unavailable")
	}
	snapshot, err := s.sandbox(ctx, session.SandboxName)
	if err != nil {
		return err
	}
	environment, found, err := environmentReader.GetEnvironment(ctx, snapshot)
	if err != nil {
		return status.Error(codes.Unavailable, "sandbox environment unavailable")
	}
	target := environment.GetTarget()
	if !found || snapshot.UID != session.SandboxUID || target.GetUid() != session.SandboxUID {
		return store.ErrNotFound
	}
	grantee := identityKey(sender)
	recipient := inboxaccess.Recipient{
		Name: target.GetName(), UID: types.UID(target.GetUid()), InboxTags: environment.GetConfiguration().GetInboxTags(),
	}
	if !inboxaccess.Permits(s.SendRules, grantee, recipient) {
		return status.Error(codes.PermissionDenied, "caller may not message this Session")
	}
	return nil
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
	caller, err := s.caller(ctx)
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
