package recordstore

import (
	"context"
	"database/sql"
	"errors"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/api/environmentpb"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/environmentapi"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/sqlcdb"
	"google.golang.org/protobuf/proto"
	"k8s.io/apimachinery/pkg/types"
)

// Records applies service write policies to the Environment store.
type Records struct {
	// WakeDebit is set only on the request-local writer for an automatic wake.
	WakeDebit func(context.Context, *sql.Tx) error
	// Store holds the rows.
	Store *Store
}

func (r Records) Get(ctx context.Context, key types.NamespacedName) (*environmentapi.Environment, error) {
	return r.Store.Get(ctx, key)
}

// IsConflict identifies writes that can be retried after rereading the Environment.
func IsConflict(err error) bool {
	return errors.Is(err, ErrChanged) || errors.Is(err, ErrVolumeConflict)
}

// CreateActor records the authenticated creator: a service, an Identity, or a service acting for an Identity.
// A direct Identity has no service actor.
type CreateActor struct {
	ServiceSPIFFEID string
	IdentityUID     string
}

// CreateWithReceipt commits the launch and its immutable retry evidence together.
func (r Records) CreateWithReceipt(ctx context.Context, environment *environmentapi.Environment, caller CreateActor, request *environmentpb.CreateEnvironmentRequest) error {
	original := proto.CloneOf(request)
	original.ActingIdentityUid = "" // Stored separately as the initial Identity pin.
	wire, err := proto.Marshal(original)
	if err != nil {
		return err
	}
	receipt := &sqlcdb.ProjectCreateReceiptParams{
		CreatorSpiffeID: caller.ServiceSPIFFEID, InitialIdentityUID: request.GetActingIdentityUid(), RequestProto: wire,
	}
	if caller.IdentityUID != "" {
		receipt.CreatorIdentityUID = &caller.IdentityUID
	}
	return r.Store.create(ctx, environment, receipt)
}

func (r Records) Create(ctx context.Context, environment *environmentapi.Environment) error {
	return r.Store.create(ctx, environment, nil)
}

// WriteSpec applies change to the spec of environment as read, writes the spec over that record, and sets environment to the
// result.
func (r Records) WriteSpec(ctx context.Context, environment *environmentapi.Environment, change func(*environmentapi.EnvironmentSpec)) error {
	change(&environment.Spec)
	return r.Store.writeSpec(ctx, environment, r.WakeDebit)
}

// WriterKey uses the empty name for namespace-wide claim sync.
func WriterKey(namespace, name string) string {
	return "agentplane/environment/" + namespace + "/" + name
}

// WriteBinding excludes a concurrent claim sync from the start of registration
// until the new key is visible to its list. Independent binds can overlap.
func (r Records) WriteBinding(ctx context.Context, environment *environmentapi.Environment, register func(context.Context) error) error {
	return r.Store.writeSpec(ctx, environment, func(ctx context.Context, tx *sql.Tx) error {
		acquired, err := r.Store.queries.WithTx(tx).TryBindingLock(ctx, WriterKey(environment.Namespace, ""))
		if err != nil {
			return err
		}
		if !acquired {
			return ErrChanged
		}
		return register(ctx)
	})
}

// RequestDeletion marks the record environment was read as deleted. The controller tears the Environment down, then removes
// it.
func (r Records) RequestDeletion(ctx context.Context, environment *environmentapi.Environment) error {
	return r.Store.RequestDeletion(ctx, environment)
}

// creation returns only the authenticated caller's immutable receipt for this UID.
func (r Records) creation(ctx context.Context, uid string, caller CreateActor) (*environmentpb.CreateEnvironmentRequest, error) {
	row, err := r.Store.queries.GetEnvironmentReceipt(ctx, uid)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var identityUID string
	if row.CreatorIdentityUID != nil {
		identityUID = *row.CreatorIdentityUID
	}
	if row.CreatorSpiffeID != caller.ServiceSPIFFEID || identityUID != caller.IdentityUID {
		return nil, nil
	}
	var original environmentpb.CreateEnvironmentRequest
	if proto.Unmarshal(row.RequestProto, &original) != nil || original.GetActingIdentityUid() != "" {
		return nil, nil
	}
	original.ActingIdentityUid = row.InitialIdentityUID
	return &original, nil
}

// MatchesCreation compares the receipt with the complete original request.
func (r Records) MatchesCreation(ctx context.Context, uid string, caller CreateActor, request *environmentpb.CreateEnvironmentRequest) (bool, error) {
	original, err := r.creation(ctx, uid, caller)
	if err != nil || original == nil {
		return false, err
	}
	return proto.Equal(original, request), nil
}
