// Package rpc serves the Notification Service's gRPC API.
//
// Methods admits workload SVIDs and exact service SVID diagnostic grants before each RPC.
// Workloads act for the live Identity their credential names.
package rpc

import (
	"context"
	"time"

	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	"github.com/agentydragon/ducktape/agentplane/notification_service/api/notifications/notificationspb"
	githubmodel "github.com/agentydragon/ducktape/agentplane/notification_service/internal/sources/github/model" // Distinguishes GitHub-owned types from common notification model types.
	githubstate "github.com/agentydragon/ducktape/agentplane/notification_service/internal/sources/github/state" // Distinguishes GitHub persistence from local state values.
	"github.com/agentydragon/ducktape/agentplane/notification_service/internal/storagecodec"
	"github.com/agentydragon/ducktape/agentplane/notification_service/internal/subscriptionstore"

	"github.com/agentydragon/ducktape/agentplane/postgres/wakeups"
	dispatcherpb "github.com/agentydragon/ducktape/agentplane/session_dispatcher/dispatcher/api/session/session_dispatcherpb"
	"github.com/google/uuid"
	"google.golang.org/grpc"
)

// Actions reads the next page of an Action request's events after a sequence, if the owner's
// Identity incarnation submitted the request. A subscription is refused when it cannot, so a caller cannot follow
// another's requests.
type Actions interface {
	Events(ctx context.Context, owner subscriptionstore.Owner, requestID uuid.UUID, afterSequence int64) ([]storagecodec.ActionEvent, error)
}

type Sessions interface {
	ListSubscriptions(context.Context, *dispatcherpb.ListSubscriptionsRequest, ...grpc.CallOption) (*dispatcherpb.ListSubscriptionsResponse, error)
	GetSession(context.Context, *dispatcherpb.GetSessionRequest, ...grpc.CallOption) (*dispatcherpb.GetSessionResponse, error)
}

// GitHub authorizes a GitHub source: it returns the access the service's GitHub App reads the source under, or
// the client's typed errors (package github/client) when it cannot.
type GitHub interface {
	Authorize(ctx context.Context, source githubmodel.Source) (githubstate.AccessKey, error)
}

// Options are what the servicers read and whom they admit.
type Options struct {
	Store *subscriptionstore.Store
	// Wakeups must listen to wakeup.SubscriptionChannel, which the Session watches follow.
	Wakeups *wakeups.Hub
	Actions Actions
	// GitHub is nil while the provider is off: a GitHub source is then refused.
	GitHub   GitHub
	Sessions Sessions
	// OperatorReaderServices are exact component SVIDs allowed to read Session diagnostics, independently of agent Identity admission.
	OperatorReaderServices []string
	// RequestTimeout bounds a call's backend work and each write to a watch stream.
	RequestTimeout time.Duration
}

// Methods admits live workload Identities; handlers enforce resource ownership.
// Only the named diagnostic methods additionally admit exact configured service SVIDs.
func Methods(options Options, resolver *auth.SVIDResolver) (auth.Methods, error) {
	owners := auth.AnySubject(resolver)
	methods := auth.Methods{
		notificationspb.Notifications_CreateSubscription_FullMethodName: owners,
		notificationspb.Notifications_ListSubscriptions_FullMethodName:  owners,
		notificationspb.Notifications_GetSubscription_FullMethodName:    owners,
		notificationspb.Notifications_RenewSubscription_FullMethodName:  owners,
		notificationspb.Notifications_CancelSubscription_FullMethodName: owners,
		notificationspb.Notifications_WatchSubscriptions_FullMethodName: owners,
	}
	// Dispatcher watches are read by subscription ID; only the Dispatcher could prove a workload owns one.
	providerStatus, err := auth.Services(options.OperatorReaderServices)
	if err != nil {
		return nil, err
	}
	methods[notificationspb.Notifications_WatchProviderSubscriptionStatus_FullMethodName] = providerStatus
	return methods.WithServiceCallers([]string{notificationspb.Notifications_WatchSubscriptions_FullMethodName}, options.OperatorReaderServices)
}
