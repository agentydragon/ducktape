package notifications

import (
	"time"

	n "github.com/agentydragon/ducktape/agentplane/notification_service/api/notifications/notificationspb"
	d "github.com/agentydragon/ducktape/agentplane/session_dispatcher/dispatcher/api/session/session_dispatcherpb"
	"google.golang.org/protobuf/proto"
)

// Keep the existing CLI output format for scripts and human readers.
func subscriptionView(s *d.MailboxSubscription) *n.Subscription {
	if s == nil {
		return nil
	}
	return &n.Subscription{Id: s.SubscriptionId, SessionId: s.SessionId, Source: s.Source, IdempotencyKey: proto.String(s.IdempotencyKey), Version: proto.Int64(s.Version), Cancelled: s.Cancelled, ExpiresAt: s.ExpiresAt, Expired: !s.ExpiresAt.AsTime().After(time.Now())}
}
