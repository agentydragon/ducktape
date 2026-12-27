package sqlcdb

import (
	"context"

	legacy "github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/recordstore/legacy"
)

// ProjectLegacySpec keeps the historical insert on the backfill's transaction.
// Compile the insert against the schema those migrations actually see.
func (q *Queries) ProjectLegacySpec(ctx context.Context, fields ProjectSpecParams) error {
	return legacy.New(q.db).ProjectSpec(ctx, legacy.ProjectSpecParams(fields))
}
