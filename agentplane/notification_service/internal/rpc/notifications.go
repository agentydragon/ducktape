package rpc

import (
	"time"

	"github.com/agentydragon/ducktape/agentplane/notification_service/internal/subscriptionstore"
)

type Notifications struct {
	store   *subscriptionstore.Store
	github  GitHub
	timeout time.Duration
}

func NewNotifications(options Options) *Notifications {
	return &Notifications{store: options.Store, github: options.GitHub, timeout: options.RequestTimeout}
}
