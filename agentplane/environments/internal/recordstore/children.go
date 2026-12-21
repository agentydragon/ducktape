package recordstore

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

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
	// Check the version under a row lock. A concurrent stop or delete must
	// either precede this reservation or encounter it during teardown.
	var id uuid.UUID
	err := s.db.QueryRowContext(ctx, `INSERT INTO sandbox_child_create (sandbox_uid,attempt,kind,name)
 SELECT uid,$3,$4,$5 FROM sandbox_record WHERE uid=$1 AND resource_version=$2 FOR UPDATE
 ON CONFLICT DO NOTHING RETURNING attempt`, sb.UID, sb.ResourceVersion, op.Attempt, op.Kind, op.Name).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrChanged
	}
	return err
}

func (s *Store) PendingChildCreate(ctx context.Context, uid types.UID) (*ChildCreate, error) {
	var op ChildCreate
	err := s.db.QueryRowContext(ctx, `SELECT attempt,kind,name FROM sandbox_child_create WHERE sandbox_uid=$1`, uid).Scan(&op.Attempt, &op.Kind, &op.Name)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &op, nil
}

func (s *Store) FinishChildCreate(ctx context.Context, uid types.UID, attempt uuid.UUID) error {
	result, err := s.db.ExecContext(ctx, `DELETE FROM sandbox_child_create WHERE sandbox_uid=$1 AND attempt=$2`, uid, attempt)
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if n != 1 {
		return fmt.Errorf("child create %s: %w", attempt, ErrChanged)
	}
	return nil
}
