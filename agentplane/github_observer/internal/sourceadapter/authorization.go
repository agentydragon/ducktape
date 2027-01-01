package sourceadapter

import (
	"context"

	"github.com/agentydragon/ducktape/agentplane/github_observer/internal/sources/github/publication"
	githubstate "github.com/agentydragon/ducktape/agentplane/github_observer/internal/sources/github/state"
	"github.com/agentydragon/ducktape/agentplane/github_observer/internal/transaction"
	githubmodel "github.com/agentydragon/ducktape/agentplane/subscriptions/github/model"
	"github.com/agentydragon/ducktape/agentplane/subscriptions/model"
	"github.com/google/uuid"
)

// PreparedSubscription keeps the stored creation and authorized access together
// through the subscription transaction.
type PreparedSubscription struct {
	CreationProto []byte
	source        githubmodel.Source
	access        githubstate.AccessKey
	subject       githubstate.SubjectKey
}

// LockTx locks shared ingress state before the subscription lock.
func (p PreparedSubscription) LockTx(ctx context.Context, tx transaction.Tx) error {
	return githubstate.Lock(ctx, tx)
}

// BindTx runs only after idempotency replay and quota checks.
func (p PreparedSubscription) BindTx(ctx context.Context, tx transaction.Tx) (model.SubscriptionBinding, error) {
	if err := githubstate.GrantTx(ctx, tx, p.access, p.source.Repository); err != nil {
		return model.SubscriptionBinding{}, err
	}
	return publication.BindSubscriptionTx(ctx, tx, p.access.AppID, p.access.InstallationID, p.access.RepositoryID, p.subject.Kind, p.subject.Key)
}

// InitializeTx writes creation snapshots after the subscription exists.
func (p PreparedSubscription) InitializeTx(ctx context.Context, tx transaction.Tx, id uuid.UUID) error {
	return publication.InitializeSubscriptionTx(ctx, tx, id, p.source,
		p.access.AppID, p.access.InstallationID, p.access.RepositoryID, p.subject.Kind, p.subject.Key)
}
