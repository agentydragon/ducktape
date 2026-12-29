// Package management implements the EnvironmentService's Environment mutations.
package management

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"time"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/client/observedstate"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/client/reference"
	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"

	"github.com/agentydragon/ducktape/agentplane/canonicaluuid"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/api/environmentpb"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/environmentapi"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/environmentclaims"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/environmentreader"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/recordstore"
	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	"github.com/agentydragon/ducktape/agentplane/policy/client/identityclaims"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/durationpb"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/validation"
	"k8s.io/client-go/util/retry"
)

// Access scopes Environment operations to one namespace and caller identity.
type Access struct {
	namespace  string
	identities auth.IdentityUIDReader
	claims     *environmentclaims.Owner
	records    Records
	reader     *environmentreader.Reader
	actor      Actor
	// minimumIdleSuspend is the shortest idle suspend duration a caller may set.
	minimumIdleSuspend time.Duration
	// acceptTemplates lets a create name a template instead of giving a spec.
	acceptTemplates bool
}

// Records reads and writes the Environments, as recordstore.Records does.
type Records interface {
	environmentreader.Records
	MatchesCreation(ctx context.Context, uid, caller string, request *environmentpb.CreateEnvironmentRequest) (bool, error)
	WriteBinding(context.Context, *environmentapi.Environment, func(context.Context) error) error
	CreateWithReceipt(ctx context.Context, environment *environmentapi.Environment, caller string, request *environmentpb.CreateEnvironmentRequest) error
	WriteSpec(ctx context.Context, environment *environmentapi.Environment, change func(*environmentapi.EnvironmentSpec)) error
	RequestDeletion(ctx context.Context, environment *environmentapi.Environment) error
}

// Actor is the service principal whose idempotent creation receipt is recorded.
type Actor struct{ ServiceSPIFFEID string }

// New creates access for a directly admitted service principal. records reads and writes the Environments and lists the
// templates; identities resolves the live incarnation of Identities in namespace; claims holds the Identity claims of
// the Environments it binds; minimumIdleSuspend is the shortest idle suspend duration a caller may set;
// acceptTemplates lets a create name a template instead of giving a spec.
func New(
	namespace string, records Records, identities auth.IdentityUIDReader, claims *environmentclaims.Owner, actor Actor,
	minimumIdleSuspend time.Duration, acceptTemplates bool,
) (*Access, error) {
	if namespace == "" || records == nil || identities == nil || claims == nil || actor.ServiceSPIFFEID == "" || minimumIdleSuspend <= 0 {
		return nil, errors.New("Environment namespace, Environment records, Identity reader, Identity claims, service actor and a positive minimum idle suspend duration are required")
	}
	if err := auth.ValidateServiceCallers([]string{actor.ServiceSPIFFEID}); err != nil {
		return nil, err
	}
	reader, err := environmentreader.New(namespace, records, identities)
	if err != nil {
		return nil, err
	}
	return &Access{
		namespace: namespace, identities: identities, claims: claims, records: records, reader: reader, actor: actor,
		minimumIdleSuspend: minimumIdleSuspend, acceptTemplates: acceptTemplates,
	}, nil
}

// Create validates and creates a running Environment, applying the process defaults and recording an
// immutable caller/request intent so an identical retry is idempotent.
func (a *Access) Create(ctx context.Context, request *environmentpb.CreateEnvironmentRequest) (*identitypb.EnvironmentTarget, error) {
	if err := validateCreate(request, a.minimumIdleSuspend); err != nil {
		return nil, err
	}
	if existing, err := a.retry(ctx, request); err != nil {
		return nil, err
	} else if existing != nil {
		return &identitypb.EnvironmentTarget{Namespace: existing.Namespace, Name: existing.Name, Uid: string(existing.UID)}, nil
	}

	// Old callers may still send retired launch settings. Recover an exact
	// receipt above, but never acknowledge a new launch we cannot perform.
	if len(request.ProtoReflect().GetUnknown()) != 0 {
		return nil, &InvalidEnvironmentError{Reason: "unsupported Environment creation fields"}
	}
	if request.GetSpec() == nil && !a.acceptTemplates {
		return nil, &InvalidEnvironmentError{Reason: "a spec is required; templates no longer start new Environments"}
	}

	workspace, harness := volumeUIDs(request)
	if (workspace != "" && !canonicaluuid.Valid(workspace)) || (harness != "" && !canonicaluuid.Valid(harness)) {
		return nil, &InvalidEnvironmentError{Reason: "supplied Volume UIDs must be canonical UUIDs"}
	}
	if workspace != "" && workspace == harness {
		return nil, &InvalidEnvironmentError{Reason: "workspace and harness store must use distinct Volumes"}
	}

	// A retry can recover the recorded result even after the Identity is gone.
	// Only a new launch waits for a freshly created UID to reach the policy watch.
	name, err := a.WaitForIdentityName(ctx, request.GetActingIdentityUid())
	if err != nil {
		return nil, err
	}
	identity, err := a.requireIdentity(ctx, name)
	if err != nil {
		return nil, err
	}
	if expected := request.GetActingIdentityUid(); expected != identity.UID {
		return nil, &InvalidEnvironmentError{Reason: fmt.Sprintf("Identity %s no longer has the requested UID", identity.Name)}
	}
	resource, err := environmentForCreate(request, a.namespace, identity)
	if err != nil {
		return nil, err
	}
	if err := a.records.CreateWithReceipt(ctx, resource, a.actor.ServiceSPIFFEID, request); err != nil {
		existing, retryErr := a.retry(ctx, request)
		if retryErr != nil {
			return nil, retryErr
		}
		if existing == nil {
			return nil, err
		}
		return &identitypb.EnvironmentTarget{Namespace: existing.Namespace, Name: existing.Name, Uid: string(existing.UID)}, nil
	}
	// The claim key holds the UID the create just assigned, so this is the earliest the claim can be made. The
	// controller starts nothing until it holds the claim, and an Environment whose claim fails is deleted again.
	if err := a.claims.Register(ctx, identity, environmentclaims.Key(resource)); err != nil {
		if deleteErr := a.deleteUnclaimed(ctx, resource); deleteErr != nil {
			slog.ErrorContext(ctx, "delete the Environment whose Identity claim failed", "environment", resource.Name, "error", deleteErr)
		}
		return nil, claimError(identity.Name, err)
	}
	return &identitypb.EnvironmentTarget{Namespace: resource.Namespace, Name: resource.Name, Uid: string(resource.UID)}, nil
}

// Suspend requests that the exact current Environment stop. It does not wait for controller status.
func (a *Access) Suspend(ctx context.Context, name, uid string) error {
	if uid == "" {
		return &InvalidEnvironmentError{Reason: "Environment UID is required"}
	}
	return a.setStopped(ctx, name, uid)
}

// updateUnlessDeleting rechecks the UID and deletion state on each conflict retry.
// A suspended Environment is still eligible for updates.
func (a *Access) updateUnlessDeleting(ctx context.Context, name, uid string, update func(*environmentapi.Environment) error) error {
	return retry.OnError(retry.DefaultRetry, recordstore.IsConflict, func() error {
		resource, err := a.incarnation(ctx, name, uid)
		if err != nil {
			return err
		}
		if resource.DeletionTimestamp != nil {
			return &EnvironmentTearingDownError{Name: name}
		}
		return update(resource)
	})
}

// SetWakeOnSend changes the durable wake policy on the UID selected by the caller.
func (a *Access) SetWakeOnSend(ctx context.Context, name, uid string, wakeOnSend bool) error {
	return a.updateUnlessDeleting(ctx, name, uid, func(resource *environmentapi.Environment) error {
		if resource.Spec.WakeOnSend == wakeOnSend {
			return nil
		}
		return a.records.WriteSpec(ctx, resource, func(spec *environmentapi.EnvironmentSpec) { spec.WakeOnSend = wakeOnSend })
	})
}

// SetIdleSuspendAfter changes the idle suspend policy on the UID selected by the caller. A nil
// duration clears the policy.
func (a *Access) SetIdleSuspendAfter(ctx context.Context, name, uid string, value *durationpb.Duration) error {
	var duration *metav1.Duration
	if value != nil {
		if err := validateIdleSuspendAfter(value, a.minimumIdleSuspend); err != nil {
			return err
		}
		duration = &metav1.Duration{Duration: value.AsDuration()}
	}
	return a.updateUnlessDeleting(ctx, name, uid, func(resource *environmentapi.Environment) error {
		if sameDuration(resource.Spec.IdleSuspendAfter, duration) {
			return nil
		}
		return a.records.WriteSpec(ctx, resource, func(spec *environmentapi.EnvironmentSpec) { spec.IdleSuspendAfter = duration })
	})
}

// WaitForIdentityName allows a newly created Identity to reach the Policy watch
// before a launch or rebind. Callers must recheck the UID before writing.
func (a *Access) WaitForIdentityName(ctx context.Context, uid string) (string, error) {
	catalog, ok := a.identities.(interface {
		WaitForUID(context.Context, string) (auth.Identity, error)
	})
	if !ok {
		return "", errors.New("identity catalog unavailable")
	}
	wait, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	selected, err := catalog.WaitForUID(wait, uid)
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return "", &InvalidEnvironmentError{Reason: "unknown identity UID"}
	}
	if err != nil {
		return "", err
	}
	return selected.Name, nil
}

// ResolveIdentity pins the name chosen by the operator to its current incarnation.
// A change between this read and the patch is refused by SetIdentity.
func (a *Access) ResolveIdentity(ctx context.Context, name string) (*identitypb.Identity, error) {
	if name == "" {
		return nil, nil
	}
	uid, found, err := a.identities.GetIdentityUID(ctx, name)
	if err != nil {
		return nil, fmt.Errorf("read Identity %s: %w", name, err)
	}
	if !found || uid == "" {
		return nil, &InvalidEnvironmentError{Reason: fmt.Sprintf("Identity %s is unavailable", name)}
	}
	return &identitypb.Identity{Name: name, Uid: uid}, nil
}

// SetIdentity writes spec.identity over the Environment as read, which must have stopped: an incarnation never changes
// identity. The claim on the new Identity is registered before the write and reconciled by sync if it fails; the claim on the
// former Identity is released once the write has committed.
func (a *Access) SetIdentity(ctx context.Context, name, uid string, expected *identitypb.Identity) error {
	if expected != nil && (expected.GetName() == "" || expected.GetUid() == "") {
		return &InvalidEnvironmentError{Reason: "the exact Identity name and UID are required"}
	}
	return a.updateUnlessDeleting(ctx, name, uid, func(resource *environmentapi.Environment) error {
		if expected != nil {
			current, err := a.ResolveIdentity(ctx, expected.GetName())
			if err != nil {
				return err
			}
			if current.GetUid() != expected.GetUid() {
				return &EnvironmentConflictError{Name: "Identity changed; refresh and try again"}
			}
		}
		if expected == nil {
			if resource.Spec.Identity == nil {
				return nil
			}
			if !stopped(resource) {
				return &EnvironmentNotStoppedError{Name: name}
			}
			// The write overwrites resource with the stored record, so the former claim is captured first.
			former := resource.DeepCopy()
			if err := a.records.WriteSpec(ctx, resource, func(spec *environmentapi.EnvironmentSpec) { spec.Identity = nil }); err != nil {
				return err
			}
			a.releaseFormer(ctx, former, "")
			return nil
		}
		if resource.Spec.Identity.Matches(expected.GetName(), expected.GetUid()) {
			return nil
		}
		if !stopped(resource) {
			return &EnvironmentNotStoppedError{Name: name}
		}
		former := resource.DeepCopy()
		// Never reuse a claim when rebinding A -> B -> A. An earlier
		// release can arrive after both writes have committed.
		bound := &environmentapi.IdentityRef{Name: expected.GetName(), UID: expected.GetUid(), ClaimID: rand.Text()}
		resource.Spec.Identity = bound
		if err := a.records.WriteBinding(ctx, resource, func(ctx context.Context) error {
			if err := a.claims.Register(ctx, auth.Identity{Name: bound.Name, UID: bound.UID}, environmentclaims.Key(resource)); err != nil {
				return claimError(bound.Name, err)
			}
			return nil
		}); err != nil {
			// A commit error can be ambiguous. Sync reaps unused claims.
			return err
		}
		a.releaseFormer(ctx, former, bound.UID)
		return nil
	})
}

// releaseFormer releases the claim on the Identity the Environment named before a committed change. The change stays
// committed when this fails: the next sync (or the controller's next reconcile) drops the stray claim, which only
// delays an Identity delete.
func (a *Access) releaseFormer(ctx context.Context, before *environmentapi.Environment, newUID string) {
	ref := before.Spec.Identity
	if ref == nil {
		return
	}
	uid := ref.UID
	if uid == "" || uid == newUID {
		// An unpinned historical reference carries no usable Identity. The controller's claim sync
		// removes any claim it left behind; this authoring path never recovers one by name.
		return
	}
	err := a.claims.Release(ctx, uid, environmentclaims.Key(before))
	if err != nil {
		slog.WarnContext(ctx, "release the claim on the former Identity; the next sync repairs it", "environment", before.Name, "error", err)
	}
}

// claimError says why a bind was refused: the Identity died, or its claim could not be made.
func claimError(identity string, err error) error {
	if errors.Is(err, identityclaims.ErrIdentityGone) {
		return &InvalidEnvironmentError{Reason: fmt.Sprintf("Identity %s does not exist or is being deleted", identity)}
	}
	return fmt.Errorf("claim Identity %s: %w", identity, err)
}

// stopped is whether nothing runs as the Environment, as the controller last reported: it never reported, or the
// workload stopped.
func stopped(resource *environmentapi.Environment) bool {
	return (resource.Status.OperatingMode == "" || resource.Status.StopStage == observedstate.StopStageStopped)
}

// deleteUnclaimed deletes an Environment just created whose Identity claim failed, as the controller may have changed it
// since.
func (a *Access) deleteUnclaimed(ctx context.Context, resource *environmentapi.Environment) error {
	return retry.OnError(retry.DefaultRetry, recordstore.IsConflict, func() error {
		current, err := a.incarnation(ctx, resource.Name, string(resource.UID))
		var missing *EnvironmentNotFoundError
		if errors.As(err, &missing) {
			return nil
		}
		if err != nil || current.DeletionTimestamp != nil {
			return err
		}
		err = a.records.RequestDeletion(ctx, current)
		if errors.Is(err, recordstore.ErrNotFound) {
			return nil
		}
		return err
	})
}

// Delete begins teardown of the exact current Environment. Running Environments are refused; repeated
// requests against an Environment already deleting are idempotent.
func (a *Access) Delete(ctx context.Context, name, uid string) error {
	if uid == "" {
		return &InvalidEnvironmentError{Reason: "Environment UID is required"}
	}
	return retry.OnError(retry.DefaultRetry, recordstore.IsConflict, func() error {
		resource, err := a.incarnation(ctx, name, uid)
		if err != nil {
			return err
		}
		return a.beginTeardown(ctx, resource, name, uid)
	})
}

func (a *Access) setStopped(ctx context.Context, name, uid string) error {
	return a.updateUnlessDeleting(ctx, name, uid, func(resource *environmentapi.Environment) error {
		if !resource.Spec.Running {
			return nil
		}
		return a.records.WriteSpec(ctx, resource, func(spec *environmentapi.EnvironmentSpec) { spec.Running = false })
	})
}

func (a *Access) beginTeardown(ctx context.Context, resource *environmentapi.Environment, name, uid string) error {
	if resource.UID != types.UID(uid) {
		return &EnvironmentNotFoundError{Name: name}
	}
	if resource.DeletionTimestamp != nil {
		return nil
	}
	switch resource.Status.OperatingMode {
	case environmentapi.OperatingModeRunning:
		return &EnvironmentRunningError{Name: name}
	case environmentapi.OperatingModeSuspended:
		// A concurrent wake can win the version check and leave the old
		// suspended status visible on our retry.
		if resource.Spec.Running && !resource.IdleAtCurrentGeneration() {
			return &EnvironmentRunningError{Name: name}
		}
		return a.records.RequestDeletion(ctx, resource)
	default:
		return &EnvironmentModeUnknownError{Name: name}
	}
}

// requireIdentity returns the live Identity a new Environment will act as, or refuses when it does not exist or is
// being deleted.
func (a *Access) requireIdentity(ctx context.Context, name string) (auth.Identity, error) {
	uid, found, err := a.identities.GetIdentityUID(ctx, name)
	if err != nil {
		return auth.Identity{}, fmt.Errorf("read Identity: %w", err)
	}
	if !found || uid == "" {
		return auth.Identity{}, &InvalidEnvironmentError{Reason: fmt.Sprintf("Identity %s does not exist or is being deleted", name)}
	}
	return auth.Identity{Name: name, UID: uid}, nil
}

// retry returns the Environment an earlier identical create by this caller made, nil when the name is free, and a
// conflict when the name is taken by anything else.
func (a *Access) retry(ctx context.Context, request *environmentpb.CreateEnvironmentRequest) (*environmentapi.Environment, error) {
	name := request.GetName()
	resource, err := a.read(ctx, name)
	if err != nil {
		var missing *EnvironmentNotFoundError
		if errors.As(err, &missing) {
			return nil, nil
		}
		return nil, err
	}
	if resource.DeletionTimestamp != nil {
		return nil, &EnvironmentConflictError{Name: name}
	}
	matches, err := a.records.MatchesCreation(ctx, string(resource.UID), a.actor.ServiceSPIFFEID, request)
	if err != nil {
		return nil, err
	}
	if !matches {
		return nil, &EnvironmentConflictError{Name: name}
	}
	return resource, nil
}

func (a *Access) incarnation(ctx context.Context, name, uid string) (*environmentapi.Environment, error) {
	resource, err := a.read(ctx, name)
	if err != nil {
		return nil, err
	}
	if string(resource.UID) != uid {
		return nil, &EnvironmentNotFoundError{Name: name}
	}
	return resource, nil
}

func (a *Access) read(ctx context.Context, name string) (*environmentapi.Environment, error) {
	view, err := a.reader.Get(ctx, name)
	if err != nil {
		if status.Code(err) == codes.NotFound {
			return nil, &EnvironmentNotFoundError{Name: name}
		}
		return nil, err
	}
	return view.Resource, nil
}

func environmentForCreate(
	request *environmentpb.CreateEnvironmentRequest,
	namespace string,
	identity auth.Identity,
) (*environmentapi.Environment, error) {
	workspace, harness := volumeUIDs(request)
	inboxTags := uniqueSorted(request.GetInboxTags())
	resource := &environmentapi.Environment{
		Namespace: namespace, Name: request.GetName(), Preset: request.Preset,
		Spec: environmentapi.EnvironmentSpec{
			WorkspaceVolumeUID: workspace, HarnessStoreUID: harness,
			Template: request.GetTemplate(), Running: true, Identity: &environmentapi.IdentityRef{Name: identity.Name, UID: identity.UID},
			WakeOnSend: request.GetWakeOnSend(), InboxTags: inboxTags,
		},
	}
	if spec := request.GetSpec(); spec != nil {
		backend, err := environmentapi.ParseBackend(spec)
		if err != nil {
			return nil, &InvalidEnvironmentError{Reason: err.Error()}
		}
		resource.Spec.Backend = backend
	}
	if request.IdleSuspendAfter != nil {
		resource.Spec.IdleSuspendAfter = &metav1.Duration{Duration: request.IdleSuspendAfter.AsDuration()}
	}
	return resource, nil
}

func volumeUIDs(request *environmentpb.CreateEnvironmentRequest) (workspace, harness string) {
	if spec := request.GetSpec(); spec != nil {
		return spec.GetWorkspace().GetVolumeUid(), spec.GetHarnessStoreUid()
	}
	return request.GetWorkspaceVolumeUid(), request.GetHarnessStoreUid()
}

func validateSource(request *environmentpb.CreateEnvironmentRequest) error {
	spec := request.GetSpec()
	if spec == nil {
		if len(validation.IsDNS1123Subdomain(request.GetTemplate())) != 0 {
			return &InvalidEnvironmentError{Reason: "a valid template or a spec is required"}
		}
		return nil
	}
	if request.GetTemplate() != "" || request.GetWorkspaceVolumeUid() != "" || request.GetHarnessStoreUid() != "" {
		return &InvalidEnvironmentError{Reason: "spec replaces template, workspace_volume_uid and harness_store_uid"}
	}
	if spec.GetWorkspace().GetVolumeUid() == "" || spec.GetHarnessStoreUid() == "" {
		return &InvalidEnvironmentError{Reason: "spec needs workspace.volume_uid and harness_store_uid"}
	}
	return nil
}

func validateCreate(request *environmentpb.CreateEnvironmentRequest, minimumIdleSuspend time.Duration) error {
	if request == nil || !reference.IsValidEnvironmentName(request.GetName()) {
		return &InvalidEnvironmentError{Reason: "a valid name is required"}
	}
	if err := validateSource(request); err != nil {
		return err
	}
	if request.GetActingIdentityUid() == "" {
		return &InvalidEnvironmentError{Reason: "the exact Identity name and UID the Environment acts as are required"}
	}
	if request.Preset != nil && !validPreset(request.GetPreset()) {
		return &InvalidEnvironmentError{Reason: "invalid preset name"}
	}
	if request.IdleSuspendAfter != nil {
		if err := validateIdleSuspendAfter(request.IdleSuspendAfter, minimumIdleSuspend); err != nil {
			return err
		}
	}
	return nil
}

// Reject protobuf durations that saturate when converted to Go's narrower duration range.
func validateIdleSuspendAfter(value *durationpb.Duration, minimum time.Duration) error {
	if err := value.CheckValid(); err != nil || value.AsDuration() < minimum || !proto.Equal(value, durationpb.New(value.AsDuration())) {
		return &InvalidEnvironmentError{Reason: fmt.Sprintf("idle suspend duration must be at least %s and representable", minimum)}
	}
	return nil
}

func validPreset(value string) bool {
	if value == "" || len(value) > 63 {
		return false
	}
	if !isAlphaNumeric(value[0]) || !isAlphaNumeric(value[len(value)-1]) {
		return false
	}
	for _, character := range value {
		if character > 0x7f {
			return false
		}
		if !isAlphaNumeric(byte(character)) && character != '-' && character != '_' && character != '.' {
			return false
		}
	}
	return true
}

func isAlphaNumeric(value byte) bool {
	return value >= 'a' && value <= 'z' || value >= 'A' && value <= 'Z' || value >= '0' && value <= '9'
}

func uniqueSorted(values []string) []string {
	values = append([]string{}, values...)
	slices.Sort(values)
	return slices.Compact(values)
}

func sameDuration(first, second *metav1.Duration) bool {
	if first == nil || second == nil {
		return first == nil && second == nil
	}
	return first.Duration == second.Duration
}
