package rpc

import (
	"context"
	"errors"
	"time"

	pb "github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/api/session_dispatcherpb"
	"github.com/agentydragon/ducktape/agentplane/github_observer/internal/sourceadapter"
	"github.com/agentydragon/ducktape/agentplane/github_observer/internal/subscriptionstore"
	"github.com/agentydragon/ducktape/agentplane/subscriptions/api/notificationspb"
	"github.com/agentydragon/ducktape/agentplane/subscriptions/model"
	"github.com/agentydragon/ducktape/agentplane/subscriptions/notificationprovider"
	"github.com/agentydragon/ducktape/agentplane/subscriptions/sourcecodec"
	"github.com/google/uuid"
	"google.golang.org/protobuf/proto"
)

func (s *Provider) RunProvider(ctx context.Context, client pb.SessionDispatcherServiceClient) error {
	return (notificationprovider.Client{Dispatcher: client}).Run(ctx, "github", s.timeout, func(ctx context.Context, provider string, watch *pb.ProviderSubscription) (notificationprovider.Follow, error) {
		follow, err := s.prepareWatch(ctx, provider, watch)
		if err != nil || follow != nil || !watch.Accepted {
			return follow, err
		}
		// RefreshFollow just renewed an existing accepted assignment. Diagnostics
		// are independent of delivery and can be retried on the next local refresh.
		id, err := uuid.Parse(watch.SubscriptionId)
		if err != nil {
			return nil, err
		}
		sub, err := s.store.ProviderSubscription(ctx, id)
		if err != nil || sub == nil {
			return nil, err
		}
		view, err := providerStatusView(*sub)
		if err != nil {
			return nil, err
		}
		_, err = client.ReportProviderStatus(ctx, &pb.ReportProviderStatusRequest{Subscription: view})
		return nil, err
	})
}

func (s *Provider) prepareWatch(ctx context.Context, provider string, watch *pb.ProviderSubscription) (notificationprovider.Follow, error) {
	if provider != "github" {
		return nil, errors.New("unexpected watch provider")
	}
	id, err := uuid.Parse(watch.GetSubscriptionId())
	if err != nil {
		return nil, err
	}
	owner := subscriptionstore.Owner{Identity: model.Identity{Name: watch.GetIdentity().GetName(), UID: watch.GetIdentity().GetUid()}}
	expires := watch.GetExpiresAt().AsTime()
	if until := time.Now().Add(2 * time.Minute); expires.After(until) {
		expires = until
	}
	if watch.GetAccepted() {
		ok, err := s.store.RefreshFollow(ctx, id, owner, expires)
		if err != nil || ok {
			return nil, err
		}
	}
	raw := new(notificationspb.Source)
	if err := proto.Unmarshal(watch.SourceSpec, raw); err != nil {
		return nil, err
	}
	if raw.GetGithub() == nil {
		return nil, errors.New("unexpected watch provider")
	}
	github, err := sourcecodec.GitHub(raw.GetGithub())
	if err != nil {
		return nil, err
	}
	if owner.Identity.Name == "" || owner.Identity.UID == "" {
		return nil, errors.New("missing Session Identity")
	}
	source := sourceadapter.WrapGitHubSource(github)
	auth, err := s.authorizeWatch(ctx, source)
	if err != nil {
		if !watch.GetAccepted() && accessDenied(err) {
			return nil, notificationprovider.ErrDenied
		}
		return nil, err
	}
	return func(ctx context.Context) error {
		return s.store.Follow(ctx, id, owner, source, auth, expires)
	}, nil
}
