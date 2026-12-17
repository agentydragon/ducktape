// Package management implements the EnvironmentService's Kubernetes mutations.
package management

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"time"
	"unicode/utf8"

	"github.com/agentydragon/ducktape/agentplane/environments/observedstate"
	"github.com/agentydragon/ducktape/agentplane/environments/reference"
	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"

	"github.com/agentydragon/ducktape/agentplane/environments/internal/recordstore"
	"github.com/agentydragon/ducktape/agentplane/environments/internal/sandboxclaims"
	"github.com/agentydragon/ducktape/agentplane/environments/internal/sandboxreader"
	"github.com/agentydragon/ducktape/agentplane/environments/internal/service/view"
	"github.com/agentydragon/ducktape/agentplane/environments/templatespec"
	environmentpb "github.com/agentydragon/ducktape/agentplane/environments/v1"
	"github.com/agentydragon/ducktape/agentplane/environments/workloadtype"
	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	"github.com/agentydragon/ducktape/agentplane/policy/identityclaims"
	sandboxapi "github.com/agentydragon/ducktape/agentplane/sandboxes/api"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/durationpb"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/validation"
	"k8s.io/client-go/util/retry"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

const maxBootstrapCharacters = 65_536

// Access scopes Sandbox operations to one namespace and caller identity.
type Access struct {
	namespace  string
	identities auth.IdentityUIDReader
	claims     *sandboxclaims.Owner
	records    Records
	reader     *sandboxreader.Reader
	actor      Actor
	templates  TemplateReader
	placement  *workloadtype.Policy
}

// Records reads and writes the Sandboxes, as recordstore.Records does.
type Records interface {
	// Reader reads the Sandboxes where the writes go.
	Reader() client.Reader
	Create(ctx context.Context, sandbox *sandboxapi.Sandbox) error
	WriteSpec(ctx context.Context, sandbox *sandboxapi.Sandbox, change func(*sandboxapi.SandboxSpec)) error
	RequestDeletion(ctx context.Context, sandbox *sandboxapi.Sandbox) error
}

// Actor is the service principal whose idempotent creation receipt is recorded.
type Actor struct{ ServiceSPIFFEID string }

type TemplateReader interface {
	Template(context.Context, string) (recordstore.Template, error)
}

type PlacementOptions struct {
	Templates TemplateReader
	Policy    workloadtype.Policy
}

type WorkloadPlacementWriter interface {
	CreateWithWorkloadPolicy(context.Context, *sandboxapi.Sandbox, string, workloadtype.Policy) error
}

// New creates access for a directly admitted service principal. records reads and writes the Sandboxes and lists the
// templates; identities resolves the live incarnation of Identities in namespace; claims holds the Identity claims of
// the Sandboxes it binds.
func New(
	namespace string, records Records, identities auth.IdentityUIDReader, claims *sandboxclaims.Owner, actor Actor,
	placement ...PlacementOptions,
) (*Access, error) {
	if namespace == "" || records == nil || identities == nil || claims == nil || actor.ServiceSPIFFEID == "" {
		return nil, errors.New("Sandbox namespace, Sandbox records, Identity reader, Identity claims and service actor are required")
	}
	if err := auth.ValidateServiceCallers([]string{actor.ServiceSPIFFEID}); err != nil {
		return nil, err
	}
	reader, err := sandboxreader.New(namespace, records.Reader(), identities)
	if err != nil {
		return nil, err
	}
	if len(placement) > 1 {
		return nil, errors.New("at most one workload placement policy may be supplied")
	}
	access := &Access{namespace: namespace, identities: identities, claims: claims, records: records, reader: reader, actor: actor}
	if len(placement) == 1 {
		if placement[0].Templates == nil {
			return nil, errors.New("workload placement policy needs a template reader")
		}
		if err := placement[0].Policy.Validate(); err != nil {
			return nil, fmt.Errorf("workload placement policy: %w", err)
		}
		access.templates = placement[0].Templates
		policy := placement[0].Policy
		access.placement = &policy
	}
	return access, nil
}

// Create validates and creates a running Sandbox, applying the process defaults and recording an
// immutable caller/request intent so an identical retry is idempotent.
func (a *Access) Create(ctx context.Context, request *environmentpb.CreateEnvironmentRequest) (*identitypb.EnvironmentTarget, error) {
	if err := validateCreate(request); err != nil {
		return nil, err
	}
	if existing, err := a.retry(ctx, request); err != nil {
		return nil, err
	} else if existing != nil {
		return &identitypb.EnvironmentTarget{Namespace: existing.Namespace, Name: existing.Name, Uid: string(existing.UID)}, nil
	}
	var checkedTemplateUID string
	if a.placement != nil {
		template, err := a.templates.Template(ctx, request.GetTemplate())
		if err != nil {
			return nil, err
		}
		workload, err := templatespec.WorkloadTypeOf(&template.Spec)
		if err != nil {
			return nil, &InvalidSandboxError{Reason: fmt.Sprintf("template %s: %v", template.Name, err)}
		}
		if err := a.placement.CheckPlacement(workload); err != nil {
			return nil, err
		}
		checkedTemplateUID = template.UID.String()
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
		return nil, &InvalidSandboxError{Reason: fmt.Sprintf("Identity %s no longer has the requested UID", identity.Name)}
	}
	intent, err := encodeCreateIntent(request, a.actor, identity.UID)
	if err != nil {
		return nil, &InvalidSandboxError{Reason: "create request cannot be recorded"}
	}

	resource := sandboxForCreate(request, a.namespace, intent, identity)
	var createErr error
	if a.placement != nil {
		writer, ok := a.records.(WorkloadPlacementWriter)
		if !ok {
			return nil, errors.New("Sandbox record writer cannot atomically enforce workload placement")
		}
		createErr = writer.CreateWithWorkloadPolicy(ctx, resource, checkedTemplateUID, *a.placement)
	} else {
		createErr = a.records.Create(ctx, resource)
	}
	if createErr != nil {
		existing, retryErr := a.retry(ctx, request)
		if retryErr != nil {
			return nil, retryErr
		}
		if existing == nil {
			return nil, createErr
		}
		return &identitypb.EnvironmentTarget{Namespace: existing.Namespace, Name: existing.Name, Uid: string(existing.UID)}, nil
	}
	// The claim key holds the UID the create just assigned, so this is the earliest the claim can be made. The
	// controller starts nothing until it holds the claim, and a Sandbox whose claim fails is deleted again.
	if err := a.claims.Register(ctx, identity, sandboxclaims.Key(resource)); err != nil {
		if deleteErr := a.deleteUnclaimed(ctx, resource); deleteErr != nil {
			slog.ErrorContext(ctx, "delete the Sandbox whose Identity claim failed", "sandbox", resource.Name, "error", deleteErr)
		}
		return nil, claimError(identity.Name, err)
	}
	return &identitypb.EnvironmentTarget{Namespace: resource.Namespace, Name: resource.Name, Uid: string(resource.UID)}, nil
}

// Suspend requests that the exact current Sandbox stop. It does not wait for controller status.
func (a *Access) Suspend(ctx context.Context, name, uid string) error {
	if uid == "" {
		return &InvalidSandboxError{Reason: "Sandbox UID is required"}
	}
	return a.setStopped(ctx, name, uid)
}

// SetWakeOnSend changes the durable wake policy on the UID selected by the caller.
func (a *Access) SetWakeOnSend(ctx context.Context, name, uid string, wakeOnSend bool) error {
	return retry.RetryOnConflict(retry.DefaultRetry, func() error {
		resource, err := a.incarnation(ctx, name, uid)
		if err != nil {
			return err
		}
		if resource.DeletionTimestamp != nil {
			return &SandboxTearingDownError{Name: name}
		}
		if resource.Spec.WakeOnSend == wakeOnSend {
			return nil
		}
		return a.records.WriteSpec(ctx, resource, func(spec *sandboxapi.SandboxSpec) { spec.WakeOnSend = wakeOnSend })
	})
}

// SetIdleSuspendAfter changes the idle suspend policy on the UID selected by the caller. A nil
// duration clears the policy.
func (a *Access) SetIdleSuspendAfter(ctx context.Context, name, uid string, value *durationpb.Duration) error {
	var duration *metav1.Duration
	if value != nil {
		if err := validateIdleSuspendAfter(value); err != nil {
			return err
		}
		duration = &metav1.Duration{Duration: value.AsDuration()}
	}
	return retry.RetryOnConflict(retry.DefaultRetry, func() error {
		resource, err := a.incarnation(ctx, name, uid)
		if err != nil {
			return err
		}
		if resource.DeletionTimestamp != nil {
			return &SandboxTearingDownError{Name: name}
		}
		if sameDuration(resource.Spec.IdleSuspendAfter, duration) {
			return nil
		}
		return a.records.WriteSpec(ctx, resource, func(spec *sandboxapi.SandboxSpec) { spec.IdleSuspendAfter = duration })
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
		return "", &InvalidSandboxError{Reason: "unknown identity UID"}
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
		return nil, &InvalidSandboxError{Reason: fmt.Sprintf("Identity %s is unavailable", name)}
	}
	return &identitypb.Identity{Name: name, Uid: uid}, nil
}

// SetIdentity writes spec.identity over the Sandbox as read, which must have stopped: an incarnation never changes
// identity. The claim on the new Identity is registered before the write and released if it fails; the claim on the
// former Identity is released once the write has committed.
func (a *Access) SetIdentity(ctx context.Context, name, uid string, expected *identitypb.Identity) error {
	if expected != nil && (expected.GetName() == "" || expected.GetUid() == "") {
		return &InvalidSandboxError{Reason: "the exact Identity name and UID are required"}
	}
	return retry.RetryOnConflict(retry.DefaultRetry, func() error {
		resource, err := a.incarnation(ctx, name, uid)
		if err != nil {
			return err
		}
		if resource.DeletionTimestamp != nil {
			return &SandboxTearingDownError{Name: name}
		}
		if expected != nil {
			current, err := a.ResolveIdentity(ctx, expected.GetName())
			if err != nil {
				return err
			}
			if current.GetUid() != expected.GetUid() {
				return &SandboxConflictError{Name: "Identity changed; refresh and try again"}
			}
		}
		if expected == nil {
			if resource.Spec.Identity == nil {
				return nil
			}
			if !stopped(resource) {
				return &SandboxNotStoppedError{Name: name}
			}
			// The write overwrites resource with the stored record, so the former claim is captured first.
			former := resource.DeepCopy()
			if err := a.records.WriteSpec(ctx, resource, func(spec *sandboxapi.SandboxSpec) { spec.Identity = nil }); err != nil {
				return err
			}
			a.releaseFormer(ctx, former, "")
			return nil
		}
		if resource.Spec.Identity.Matches(expected.GetName(), expected.GetUid()) {
			return nil
		}
		if !stopped(resource) {
			return &SandboxNotStoppedError{Name: name}
		}
		key := sandboxclaims.Key(resource)
		former := resource.DeepCopy()
		if err := a.claims.Register(ctx, auth.Identity{Name: expected.GetName(), UID: expected.GetUid()}, key); err != nil {
			return claimError(expected.GetName(), err)
		}
		bound := &sandboxapi.IdentityRef{Name: expected.GetName(), UID: expected.GetUid()}
		if err := a.records.WriteSpec(ctx, resource, func(spec *sandboxapi.SandboxSpec) { spec.Identity = bound }); err != nil {
			if releaseErr := a.claims.Release(ctx, expected.GetUid(), key); releaseErr != nil {
				slog.WarnContext(ctx, "release the claim of a rejected Identity change; the next sync repairs it", "sandbox", name, "error", releaseErr)
			}
			return err
		}
		a.releaseFormer(ctx, former, bound.UID)
		return nil
	})
}

// releaseFormer releases the claim on the Identity the Sandbox named before a committed change. The change stays
// committed when this fails: the next sync (or the controller's next reconcile) drops the stray claim, which only
// delays an Identity delete.
func (a *Access) releaseFormer(ctx context.Context, before *sandboxapi.Sandbox, newUID string) {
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
	err := a.claims.Release(ctx, uid, sandboxclaims.Key(before))
	if err != nil {
		slog.WarnContext(ctx, "release the claim on the former Identity; the next sync repairs it", "sandbox", before.Name, "error", err)
	}
}

// claimError says why a bind was refused: the Identity died, or its claim could not be made.
func claimError(identity string, err error) error {
	if errors.Is(err, identityclaims.ErrIdentityGone) {
		return &InvalidSandboxError{Reason: fmt.Sprintf("Identity %s does not exist or is being deleted", identity)}
	}
	return fmt.Errorf("claim Identity %s: %w", identity, err)
}

// stopped is whether nothing runs as the Sandbox, as the controller last reported: it never reported, or the
// workload stopped.
func stopped(resource *sandboxapi.Sandbox) bool {
	return resource.Status.OperatingMode == "" || resource.Status.StopStage == observedstate.StopStageStopped
}

// deleteUnclaimed deletes a Sandbox just created whose Identity claim failed, as the controller may have changed it
// since.
func (a *Access) deleteUnclaimed(ctx context.Context, resource *sandboxapi.Sandbox) error {
	return retry.RetryOnConflict(retry.DefaultRetry, func() error {
		current, err := a.incarnation(ctx, resource.Name, string(resource.UID))
		var missing *SandboxNotFoundError
		if errors.As(err, &missing) {
			return nil
		}
		if err != nil || current.DeletionTimestamp != nil {
			return err
		}
		return client.IgnoreNotFound(a.records.RequestDeletion(ctx, current))
	})
}

// Delete begins teardown of the exact current Sandbox. Running Sandboxes are refused; repeated
// requests against a Sandbox already deleting are idempotent.
func (a *Access) Delete(ctx context.Context, name, uid string) error {
	if uid == "" {
		return &InvalidSandboxError{Reason: "Sandbox UID is required"}
	}
	return retry.RetryOnConflict(retry.DefaultRetry, func() error {
		resource, err := a.incarnation(ctx, name, uid)
		if err != nil {
			return err
		}
		return a.beginTeardown(ctx, resource, name, uid)
	})
}

func (a *Access) setStopped(ctx context.Context, name, uid string) error {
	return retry.RetryOnConflict(retry.DefaultRetry, func() error {
		resource, err := a.incarnation(ctx, name, uid)
		if err != nil {
			return err
		}
		if resource.DeletionTimestamp != nil {
			return &SandboxTearingDownError{Name: name}
		}
		if !resource.Spec.Running {
			return nil
		}
		return a.records.WriteSpec(ctx, resource, func(spec *sandboxapi.SandboxSpec) { spec.Running = false })
	})
}

func (a *Access) beginTeardown(ctx context.Context, resource *sandboxapi.Sandbox, name, uid string) error {
	if resource.UID != types.UID(uid) {
		return &SandboxNotFoundError{Name: name}
	}
	if resource.DeletionTimestamp != nil {
		return nil
	}
	switch resource.Status.OperatingMode {
	case sandboxapi.OperatingModeRunning:
		return &SandboxRunningError{Name: name}
	case sandboxapi.OperatingModeSuspended:
		return a.records.RequestDeletion(ctx, resource)
	default:
		return &SandboxModeUnknownError{Name: name}
	}
}

// requireIdentity returns the live Identity a new Sandbox will act as, or refuses when it does not exist or is
// being deleted.
func (a *Access) requireIdentity(ctx context.Context, name string) (auth.Identity, error) {
	uid, found, err := a.identities.GetIdentityUID(ctx, name)
	if err != nil {
		return auth.Identity{}, fmt.Errorf("read Identity: %w", err)
	}
	if !found || uid == "" {
		return auth.Identity{}, &InvalidSandboxError{Reason: fmt.Sprintf("Identity %s does not exist or is being deleted", name)}
	}
	return auth.Identity{Name: name, UID: uid}, nil
}

// retry returns the Sandbox an earlier identical create by this caller made, nil when the name is free, and a
// conflict when the name is taken by anything else.
func (a *Access) retry(ctx context.Context, request *environmentpb.CreateEnvironmentRequest) (*sandboxapi.Sandbox, error) {
	name := request.GetName()
	resource, err := a.read(ctx, name)
	if err != nil {
		var missing *SandboxNotFoundError
		if errors.As(err, &missing) {
			return nil, nil
		}
		return nil, err
	}
	if resource.DeletionTimestamp != nil || !sameIntent(resource.Annotations[sandboxapi.CreateIntentAnnotation], request, a.actor) {
		return nil, &SandboxConflictError{Name: name}
	}
	return resource, nil
}

func (a *Access) incarnation(ctx context.Context, name, uid string) (*sandboxapi.Sandbox, error) {
	resource, err := a.read(ctx, name)
	if err != nil {
		return nil, err
	}
	if string(resource.UID) != uid {
		return nil, &SandboxNotFoundError{Name: name}
	}
	return resource, nil
}

func (a *Access) read(ctx context.Context, name string) (*sandboxapi.Sandbox, error) {
	view, err := a.reader.Get(ctx, name)
	if err != nil {
		if status.Code(err) == codes.NotFound {
			return nil, &SandboxNotFoundError{Name: name}
		}
		return nil, err
	}
	return view.Resource, nil
}

func sandboxForCreate(
	request *environmentpb.CreateEnvironmentRequest,
	namespace string,
	intent string,
	identity auth.Identity,
) *sandboxapi.Sandbox {
	annotations := map[string]string{sandboxapi.CreateIntentAnnotation: intent}
	labels := map[string]string{}
	if request.Preset != nil {
		labels[view.PresetLabel] = request.GetPreset()
	}
	inboxTags := uniqueSorted(request.GetInboxTags())
	resource := &sandboxapi.Sandbox{
		TypeMeta: metav1.TypeMeta{APIVersion: sandboxapi.GroupVersion.String(), Kind: reference.SandboxKind},
		ObjectMeta: metav1.ObjectMeta{
			Namespace: namespace, Name: request.GetName(), Annotations: annotations,
		},
		Spec: sandboxapi.SandboxSpec{
			WorkspaceVolumeUID: request.GetWorkspaceVolumeUid(), HarnessStoreUID: request.GetHarnessStoreUid(),
			Template: request.GetTemplate(), Running: true, Identity: &sandboxapi.IdentityRef{Name: identity.Name, UID: identity.UID},
			WakeOnSend: request.GetWakeOnSend(), InboxTags: inboxTags, Bootstrap: request.GetBootstrap(),
		},
	}
	if len(labels) > 0 {
		resource.Labels = labels
	}
	if request.IdleSuspendAfter != nil {
		resource.Spec.IdleSuspendAfter = &metav1.Duration{Duration: request.IdleSuspendAfter.AsDuration()}
	}
	return resource
}

func validateCreate(request *environmentpb.CreateEnvironmentRequest) error {
	if request == nil {
		return &InvalidSandboxError{Reason: "valid name and template are required"}
	}
	name := request.GetName()
	if !reference.IsValidSandboxName(name) || len(validation.IsDNS1123Subdomain(request.GetTemplate())) != 0 {
		return &InvalidSandboxError{Reason: "valid name and template are required"}
	}
	if request.GetActingIdentityUid() == "" {
		return &InvalidSandboxError{Reason: "the exact Identity name and UID the Environment acts as are required"}
	}
	if request.Preset != nil && !validLabelValue(request.GetPreset()) {
		return &InvalidSandboxError{Reason: "preset must be a valid label value"}
	}
	if utf8.RuneCountInString(request.GetBootstrap()) > maxBootstrapCharacters {
		return &InvalidSandboxError{Reason: "script exceeds 65536 characters"}
	}
	if request.IdleSuspendAfter != nil {
		if err := validateIdleSuspendAfter(request.IdleSuspendAfter); err != nil {
			return err
		}
	}
	return nil
}

// Reject protobuf durations that saturate when converted to Go's narrower duration range.
func validateIdleSuspendAfter(value *durationpb.Duration) error {
	if err := value.CheckValid(); err != nil || value.AsDuration() < time.Minute || !proto.Equal(value, durationpb.New(value.AsDuration())) {
		return &InvalidSandboxError{Reason: "idle suspend duration must be at least one minute and representable"}
	}
	return nil
}

func validLabelValue(value string) bool {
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

// createIntent is the receipt a create records on its Sandbox: the caller and the request it made.
// The encoding needs only to be decodable; retries are matched by sameIntent, never by its bytes.
type createIntent struct {
	Actor       *intentActor    `json:"actor,omitempty"`
	Caller      *intentCaller   `json:"caller,omitempty"`
	Request     json.RawMessage `json:"request"`
	IdentityUID string          `json:"identity_uid,omitempty"`
}

type intentActor struct {
	Kind            string `json:"kind"`
	ServiceSPIFFEID string `json:"service_spiffe_id,omitempty"`
}

type intentCaller struct {
	Namespace string `json:"namespace"`
	Name      string `json:"name"`
}

func encodeCreateIntent(request *environmentpb.CreateEnvironmentRequest, actor Actor, identityUID string) (string, error) {
	// Proto field names, as receipts have always spelled them and readers of the annotation expect.
	requestJSON, err := (protojson.MarshalOptions{UseProtoNames: true}).Marshal(withoutActingIdentity(request))
	if err != nil {
		return "", err
	}
	intent := createIntent{Request: requestJSON, IdentityUID: identityUID}
	intent.Actor = &intentActor{Kind: "service", ServiceSPIFFEID: actor.ServiceSPIFFEID}
	encoded, err := json.Marshal(intent)
	if err != nil {
		return "", err
	}
	return string(encoded), nil
}

// sameIntent reports whether recorded is a create by caller of request. A receipt that does not decode is
// someone else's.
func sameIntent(recorded string, request *environmentpb.CreateEnvironmentRequest, actor Actor) bool {
	var intent createIntent
	if err := json.Unmarshal([]byte(recorded), &intent); err != nil {
		return false
	}
	if intent.Caller != nil || intent.Actor == nil || intent.Actor.Kind != "service" || intent.Actor.ServiceSPIFFEID != actor.ServiceSPIFFEID {
		return false
	}
	if request.GetActingIdentityUid() == "" || intent.IdentityUID != request.GetActingIdentityUid() {
		return false
	}
	var recordedRequest environmentpb.CreateEnvironmentRequest
	// Pre-cutover receipts contain a routing name. Only discard that field,
	// after confirming the separately recorded, immutable Identity UID above.
	var fields map[string]json.RawMessage
	if json.Unmarshal(intent.Request, &fields) != nil || fields == nil {
		return false
	}
	delete(fields, "identity")
	canonical, err := json.Marshal(fields)
	if err != nil {
		return false
	}
	if err := protojson.Unmarshal(canonical, &recordedRequest); err != nil {
		return false
	}
	return proto.Equal(&recordedRequest, withoutActingIdentity(request))
}

// The confirmed UID lives beside the request so an older replica can still read the request
// proto in a receipt written by a newer replica.
func withoutActingIdentity(request *environmentpb.CreateEnvironmentRequest) *environmentpb.CreateEnvironmentRequest {
	if request.GetActingIdentityUid() == "" {
		return request
	}
	legacy := proto.CloneOf(request)
	legacy.ActingIdentityUid = ""
	return legacy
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
