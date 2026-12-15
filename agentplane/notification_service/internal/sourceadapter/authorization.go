package sourceadapter

import (
	"context"
	"database/sql"

	"github.com/agentydragon/ducktape/agentplane/notification_service/internal/sources/github/publication"
	githubstate "github.com/agentydragon/ducktape/agentplane/notification_service/internal/sources/github/state"
	"github.com/agentydragon/ducktape/agentplane/notification_service/internal/transaction"
	"github.com/agentydragon/ducktape/agentplane/notification_service/model"
	"github.com/google/uuid"
)

// Authorization is the closed set of successful source authorizations.
type Authorization interface{ isAuthorization() }

type (
	ActionsAuthorization struct{}
	GitHubAuthorization  struct{ Access githubstate.AccessKey }
)

func (ActionsAuthorization) isAuthorization() {}
func (GitHubAuthorization) isAuthorization()  {}

// PreparedSubscription keeps the stored creation and the source it was
// authorized for together through the subscription transaction.
type PreparedSubscription struct {
	CreationProto        []byte
	SourceProvider       string
	actionsAfterSequence sql.NullInt64
	github               *githubSubscription
}

type githubSubscription struct {
	source  GitHubSource
	access  githubstate.AccessKey
	subject githubstate.SubjectKey
}

// LockTx precedes the subscription lock for sources that share ingress state.
func (p PreparedSubscription) LockTx(ctx context.Context, tx transaction.Tx) error {
	if p.github == nil {
		return nil
	}
	return githubstate.Lock(ctx, tx)
}

// BindTx runs only after idempotency replay and quota checks.
func (p PreparedSubscription) BindTx(ctx context.Context, tx transaction.Tx) (model.SubscriptionBinding, error) {
	g := p.github
	if g == nil {
		return model.SubscriptionBinding{ActionsAfterSequence: p.actionsAfterSequence}, nil
	}
	if err := githubstate.GrantTx(ctx, tx, g.access, g.source.Repository); err != nil {
		return model.SubscriptionBinding{}, err
	}
	return publication.BindSubscriptionTx(ctx, tx, g.access.AppID, g.access.InstallationID, g.access.RepositoryID, g.subject.Kind, g.subject.Key)
}

// InitializeTx writes creation snapshots after the subscription exists.
func (p PreparedSubscription) InitializeTx(ctx context.Context, tx transaction.Tx, id uuid.UUID) error {
	g := p.github
	if g == nil {
		return nil
	}
	return publication.InitializeSubscriptionTx(ctx, tx, id, g.source.Source,
		g.access.AppID, g.access.InstallationID, g.access.RepositoryID, g.subject.Kind, g.subject.Key)
}
