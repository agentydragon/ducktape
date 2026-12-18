package rpc

import (
	"context"
	"errors"
	"time"

	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	"github.com/agentydragon/ducktape/agentplane/notification_service/api/notifications/notificationspb"
	"github.com/agentydragon/ducktape/agentplane/notification_service/internal/subscriptionstore"
	"github.com/agentydragon/ducktape/agentplane/notification_service/model"
	"github.com/agentydragon/ducktape/agentplane/postgres/wakeups"
)

// Notifications is the workloads' API: subscriptions that deliver events from a source into a Session's mailbox,
// and the watch of their status.
type Notifications struct {
	notificationspb.UnimplementedNotificationsServer
	store            *subscriptionstore.Store
	github           GitHub
	sessions         Sessions
	timeout          time.Duration
	wakeups          *wakeups.Hub
	operatorServices map[string]struct{}
	draining         context.Context
	drain            context.CancelFunc
}

func NewNotifications(options Options) *Notifications {
	draining, drain := context.WithCancel(context.Background())
	operatorServices := make(map[string]struct{}, len(options.OperatorReaderServices))
	for _, service := range options.OperatorReaderServices {
		operatorServices[service] = struct{}{}
	}
	return &Notifications{
		store: options.Store, github: options.GitHub, sessions: options.Sessions,
		timeout: options.RequestTimeout, wakeups: options.Wakeups, operatorServices: operatorServices,
		draining: draining, drain: drain,
	}
}

// Drain ends ongoing watches before graceful server shutdown.
func (s *Notifications) Drain() { s.drain() }

// identityActor is the authenticated Identity incarnation.
type identityActor struct {
	identity model.Identity
}

// admittedActor is the workload Identity Methods admitted. Its Session authority comes from the Session Dispatcher.
func (s *Notifications) admittedActor(ctx context.Context) (identityActor, error) {
	admission, err := auth.Admitted(ctx)
	if err != nil {
		return identityActor{}, admissionRefused{err}
	}
	if identity, ok := admission.(auth.IdentityAdmission); ok {
		return identityActor{identity: model.Identity{Name: identity.Caller.Identity.Name, UID: identity.Caller.Identity.UID}}, nil
	}
	return identityActor{}, admissionRefused{errors.New("workload Identity admission required")}
}
