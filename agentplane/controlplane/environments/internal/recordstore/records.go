package recordstore

import (
	"context"
	"database/sql"
	"errors"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/api/environmentpb"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/environmentapi"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/sqlcdb"
	"github.com/agentydragon/ducktape/agentplane/proto/volumepb"
	"github.com/google/uuid"
	"google.golang.org/protobuf/proto"
	"k8s.io/apimachinery/pkg/types"
)

// Records applies service write policies to the Sandbox store.
type Records struct {
	// WakeDebit is set only on the request-local writer for an automatic wake.
	WakeDebit                 func(context.Context, *sql.Tx) error
	IndependentVolumeDefaults bool
	// Store holds the rows.
	Store *Store
}

func (r Records) Get(ctx context.Context, key types.NamespacedName) (*environmentapi.Environment, error) {
	return r.Store.Get(ctx, key)
}

// IsConflict identifies writes that can be retried after rereading the Sandbox.
func IsConflict(err error) bool {
	return errors.Is(err, ErrChanged) || errors.Is(err, ErrVolumeConflict)
}

// CreateWithReceipt commits the launch and its immutable retry evidence together.
func (r Records) CreateWithReceipt(ctx context.Context, environment *environmentapi.Environment, caller string, request *environmentpb.CreateEnvironmentRequest) error {
	original := proto.CloneOf(request)
	original.ActingIdentityUid = "" // Stored separately as the initial Identity pin.
	wire, err := proto.Marshal(original)
	if err != nil {
		return err
	}
	receipt := &sqlcdb.ProjectCreateReceiptParams{
		CreatorSpiffeID: caller, InitialIdentityUID: request.GetActingIdentityUid(), RequestProto: wire,
	}
	volumes := volumePolicy{
		defaults:   r.IndependentVolumeDefaults,
		pooledPair: request.GetLaunchOrigin() != nil && (request.GetWorkspaceVolumeUid() != "" || request.GetHarnessStoreUid() != ""),
	}
	return r.Store.create(ctx, environment, volumes, receipt)
}

func (r Records) Create(ctx context.Context, environment *environmentapi.Environment) error {
	return r.Store.create(ctx, environment, volumePolicy{defaults: r.IndependentVolumeDefaults}, nil)
}

// WriteSpec applies change to the spec of sandbox as read, writes the spec over that record, and sets sandbox to the
// result.
func (r Records) WriteSpec(ctx context.Context, environment *environmentapi.Environment, change func(*environmentapi.EnvironmentSpec)) error {
	change(&environment.Spec)
	return r.Store.writeSpec(ctx, environment, r.WakeDebit)
}

// WriterKey uses the empty name for namespace-wide claim sync.
func WriterKey(namespace, name string) string { return "agentplane/sandbox/" + namespace + "/" + name }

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

// RequestDeletion marks the record sandbox was read as deleted. The controller tears the Sandbox down, then removes
// it.
func (r Records) RequestDeletion(ctx context.Context, environment *environmentapi.Environment) error {
	return r.Store.RequestDeletion(ctx, environment)
}

// creation returns only the authenticated service's immutable receipt for this UID.
func (r Records) creation(ctx context.Context, uid, caller string) (*environmentpb.CreateEnvironmentRequest, error) {
	row, err := r.Store.queries.GetEnvironmentReceipt(ctx, uid)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if row.CreatorSpiffeID != caller {
		return nil, nil
	}
	var original environmentpb.CreateEnvironmentRequest
	if proto.Unmarshal(row.RequestProto, &original) != nil || original.GetActingIdentityUid() != "" {
		return nil, nil
	}
	original.ActingIdentityUid = row.InitialIdentityUID
	return &original, nil
}

// MatchesPooledLaunch checks the original acting Identity and explicit attachments.
// The launching Identity can differ from the Identity the Environment acts as.
func (r Records) MatchesPooledLaunch(ctx context.Context, env *environmentapi.Environment, caller string) (bool, error) {
	req, err := r.creation(ctx, string(env.UID), caller)
	if err != nil || req == nil {
		return false, err
	}
	origin := req.GetLaunchOrigin()
	identity := origin.GetCallerIdentity()
	spec := &env.Spec
	if origin.GetCaller() != nil || origin.GetActionGroup() == "" || identity.GetUid() == "" || identity.GetName() == "" ||
		req.GetName() != env.Name || req.GetTemplate() == "" || req.GetTemplate() != spec.Template ||
		spec.Identity == nil || spec.Identity.UID == "" || req.GetActingIdentityUid() != spec.Identity.UID ||
		req.GetWorkspaceVolumeUid() != spec.WorkspaceVolumeUID || req.GetHarnessStoreUid() != spec.HarnessStoreUID ||
		spec.WorkspaceVolumeUID == spec.HarnessStoreUID {
		return false, nil
	}
	for raw, purpose := range map[string]volumepb.VolumePurpose{
		spec.WorkspaceVolumeUID: volumepb.VolumePurpose_VOLUME_PURPOSE_WORKSPACE,
		spec.HarnessStoreUID:    volumepb.VolumePurpose_VOLUME_PURPOSE_HARNESS_STORE,
	} {
		id, err := uuid.Parse(raw)
		if err != nil || id == uuid.Nil || id.String() != raw {
			return false, nil
		}
		v, pin, err := r.Store.Volume(ctx, id)
		if errors.Is(err, sql.ErrNoRows) {
			return false, nil
		}
		if err != nil {
			return false, err
		}
		if v.PoolUID == uuid.Nil || v.Purpose != purpose || pin == nil {
			return false, nil
		}
	}
	return true, nil
}

// MatchesCreation compares the receipt with the complete original request.
func (r Records) MatchesCreation(ctx context.Context, uid, caller string, request *environmentpb.CreateEnvironmentRequest) (bool, error) {
	original, err := r.creation(ctx, uid, caller)
	if err != nil || original == nil {
		return false, err
	}
	// Only a missing label can be supplied from the immutable receipt. Compare
	// the full request below, including caller UID, grants and unknown fields.
	if recorded := original.GetLaunchOrigin().GetCallerIdentity(); recorded != nil {
		if recorded.GetName() == "" || recorded.GetUid() == "" {
			return false, nil
		}
		if requested := request.GetLaunchOrigin().GetCallerIdentity(); requested != nil && requested.GetName() == "" {
			recorded.Name = ""
		}
	}
	return proto.Equal(original, request), nil
}
