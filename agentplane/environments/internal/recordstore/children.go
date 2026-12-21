package recordstore

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/agentydragon/ducktape/agentplane/environments/internal/sqlcdb"

	sandboxapi "github.com/agentydragon/ducktape/agentplane/sandboxes/api"
	"github.com/google/uuid"
	"k8s.io/apimachinery/pkg/types"
)

// ChildCreate is committed before an exclusive Kubernetes POST. A missing
// response is not proof the POST failed, even after a leadership change.
type ChildCreate struct {
	Attempt    uuid.UUID
	Kind, Name string
}

func (s *Store) BeginChildCreate(ctx context.Context, sb *sandboxapi.Sandbox, op ChildCreate) error {
	// Invalidate observations made before the reservation so a stale pass cannot unbind a newer credential.
	version, err := sqlcdb.New(s.db).BeginChild(ctx, sqlcdb.BeginChildParams{
		UID:             string(sb.UID),
		ResourceVersion: sb.ResourceVersion,
		Attempt:         op.Attempt,
		Kind:            string(op.Kind),
		Name:            op.Name,
	})
	if errors.Is(err, sql.ErrNoRows) {
		return ErrChanged
	}
	if err == nil {
		sb.ResourceVersion = version
	}
	return err
}

func (s *Store) PendingChildCreate(ctx context.Context, uid types.UID) (*ChildCreate, error) {
	var op ChildCreate
	childRow, err := sqlcdb.New(s.db).Child(ctx, string(uid))
	op.Attempt, op.Kind, op.Name = childRow.Attempt, childRow.Kind, childRow.Name
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &op, nil
}

func (s *Store) FinishChildCreate(ctx context.Context, uid types.UID, attempt uuid.UUID) error {
	result, err := sqlcdb.New(s.db).EndChild(ctx, sqlcdb.EndChildParams{
		SandboxUID: string(uid),
		Attempt:    attempt,
	})
	if err != nil {
		return err
	}
	n := result
	if n != 1 {
		return fmt.Errorf("child create %s: %w", attempt, ErrChanged)
	}
	return nil
}
