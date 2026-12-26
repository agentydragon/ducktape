package recordstore

import (
	"context"
	"database/sql"
	"errors"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/api/environmentpb"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/sqlcdb"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/sandboxapi"
	"google.golang.org/protobuf/proto"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// Records is where EnvironmentService and resume read and write Sandboxes: Store's rows, with Objects for every other
// kind. A write fails with the API server's error: Conflict when the record changed since the caller read it,
// AlreadyExists when a create's name is taken.
type Records struct {
	// WakeDebit is set only on the request-local writer for an automatic wake.
	WakeDebit                 func(context.Context, *sql.Tx) error
	IndependentVolumeDefaults bool
	// Objects reads and writes the API server, uncached.
	Objects client.Client
	// Store holds the rows.
	Store *Store
}

// Reader reads Sandboxes where the writes go, and every other kind from Objects.
func (r Records) Reader() client.Reader {
	return Reader{Store: r.Store, Objects: r.Objects}
}

// Create records a new Sandbox with sandbox's name, labels, annotations and spec, and sets sandbox to the record.
// CreateWithReceipt commits the launch and its immutable retry evidence together.
func (r Records) CreateWithReceipt(ctx context.Context, sandbox *sandboxapi.Sandbox, caller string, request *environmentpb.CreateEnvironmentRequest) error {
	original := proto.CloneOf(request)
	original.ActingIdentityUid = "" // Stored separately as the initial Identity pin.
	wire, err := proto.Marshal(original)
	if err != nil {
		return err
	}
	receipt := &sqlcdb.ProjectCreateReceiptParams{
		CreatorSpiffeID: caller, InitialIdentityUID: request.GetActingIdentityUid(), RequestProto: wire,
	}
	return apiError(sandbox, r.Store.create(ctx, sandbox, r.IndependentVolumeDefaults, receipt))
}

func (r Records) Create(ctx context.Context, sandbox *sandboxapi.Sandbox) error {
	return apiError(sandbox, r.Store.create(ctx, sandbox, r.IndependentVolumeDefaults, nil))
}

// WriteSpec applies change to the spec of sandbox as read, writes the spec over that record, and sets sandbox to the
// result.
func (r Records) WriteSpec(ctx context.Context, sandbox *sandboxapi.Sandbox, change func(*sandboxapi.SandboxSpec)) error {
	change(&sandbox.Spec)
	return apiError(sandbox, r.Store.writeSpec(ctx, sandbox, r.WakeDebit))
}

// WriterKey uses the empty name for namespace-wide claim sync.
func WriterKey(namespace, name string) string { return "agentplane/sandbox/" + namespace + "/" + name }

// WriteBinding excludes a concurrent claim sync from the start of registration
// until the new key is visible to its list. Independent binds can overlap.
func (r Records) WriteBinding(ctx context.Context, sandbox *sandboxapi.Sandbox, register func(context.Context) error) error {
	return apiError(sandbox, r.Store.writeSpec(ctx, sandbox, func(ctx context.Context, tx *sql.Tx) error {
		acquired, err := r.Store.queries.WithTx(tx).TryBindingLock(ctx, WriterKey(sandbox.Namespace, ""))
		if err != nil {
			return err
		}
		if !acquired {
			return ErrChanged
		}
		return register(ctx)
	}))
}

// RequestDeletion marks the record sandbox was read as deleted. The controller tears the Sandbox down, then removes
// it.
func (r Records) RequestDeletion(ctx context.Context, sandbox *sandboxapi.Sandbox) error {
	return apiError(sandbox, r.Store.RequestDeletion(ctx, sandbox))
}

// apiError is the API server's error for a refused row write.
func apiError(sandbox *sandboxapi.Sandbox, err error) error {
	switch {
	case errors.Is(err, ErrChanged), errors.Is(err, ErrVolumeConflict):
		return apierrors.NewConflict(sandboxResource, sandbox.Name, err)
	case errors.Is(err, ErrNameTaken):
		return apierrors.NewAlreadyExists(sandboxResource, sandbox.Name)
	}
	return err
}

// MatchesCreation uses the immutable Environment UID, never a reusable name
// or the current Identity binding. Missing and malformed receipts cannot authorize retries.
func (r Records) MatchesCreation(ctx context.Context, uid, caller string, request *environmentpb.CreateEnvironmentRequest) (bool, error) {
	row, err := r.Store.queries.GetEnvironmentReceipt(ctx, uid)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if row.CreatorSpiffeID != caller || row.InitialIdentityUID != request.GetActingIdentityUid() {
		return false, nil
	}
	var original environmentpb.CreateEnvironmentRequest
	if proto.Unmarshal(row.RequestProto, &original) != nil || original.GetActingIdentityUid() != "" {
		return false, nil
	}
	original.ActingIdentityUid = row.InitialIdentityUID
	return proto.Equal(&original, request), nil
}
