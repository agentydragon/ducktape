// Package environmentinventory is the Dispatcher's view of Sandboxes, read from EnvironmentService: a watched inventory
// for ordinary delivery work, and uncached reads wherever an answer authorizes work or ends a Sandbox's Sessions.
package environmentinventory

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"sync"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/api/environmentpb"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/client/observedstate"
	"github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/dispatcher"
	"github.com/agentydragon/ducktape/agentplane/grpc/streaming"
	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
)

// listPage bounds each ListEnvironments call, every item of which EnvironmentService reads afresh, so a page
// finishes well inside the unary call timeout.
const listPage = 25

// Inventory follows WatchEnvironments as a Sandbox catalog. Like an informer, it keeps the last complete view while
// its stream reconnects, and a new stream's snapshot replaces that view.
type Inventory struct {
	environments Source
	namespace    string
	identities   auth.IdentityUIDReader

	synced     chan struct{}
	markSynced sync.Once

	mu sync.Mutex
	// current holds the latest view by UID, empty until the first snapshot completes.
	current  map[string]*environmentpb.EnvironmentDescriptor
	handlers map[int]func(dispatcher.EnvironmentKey)
	next     int
}

type Source interface {
	GetEnvironment(context.Context, *environmentpb.GetEnvironmentRequest) (*environmentpb.EnvironmentDescriptor, error)
	ListEnvironments(context.Context, *environmentpb.ListEnvironmentsRequest) (*environmentpb.ListEnvironmentsResponse, error)
	Follow(context.Context, func(*environmentpb.WatchEnvironmentsResponse) error) error
}

type Remote struct {
	environmentpb.EnvironmentServiceClient
}

func (r Remote) GetEnvironment(ctx context.Context, req *environmentpb.GetEnvironmentRequest) (*environmentpb.EnvironmentDescriptor, error) {
	response, err := r.EnvironmentServiceClient.GetEnvironment(ctx, req)
	return response.GetEnvironment(), err
}

func (r Remote) ListEnvironments(ctx context.Context, req *environmentpb.ListEnvironmentsRequest) (*environmentpb.ListEnvironmentsResponse, error) {
	return r.EnvironmentServiceClient.ListEnvironments(ctx, req)
}

func (r Remote) Follow(ctx context.Context, send func(*environmentpb.WatchEnvironmentsResponse) error) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	stream, err := r.WatchEnvironments(ctx, &environmentpb.WatchEnvironmentsRequest{})
	if err != nil {
		return err
	}
	for {
		frame, err := stream.Recv()
		if err != nil {
			return err
		}
		if err := send(frame); err != nil {
			return err
		}
	}
}

func NewSource(environments Source, namespace string, identities auth.IdentityUIDReader) (*Inventory, error) {
	if environments == nil || namespace == "" || identities == nil {
		return nil, errors.New("EnvironmentService client, namespace and Identity reader are required")
	}
	return &Inventory{
		environments: environments, namespace: namespace, identities: identities,
		synced:  make(chan struct{}),
		current: map[string]*environmentpb.EnvironmentDescriptor{}, handlers: map[int]func(dispatcher.EnvironmentKey){},
	}, nil
}

// Run follows WatchEnvironments, reconnecting with backoff, until ctx ends.
func (i *Inventory) Run(ctx context.Context) error {
	return streaming.FollowSnapshots(ctx, i.follow, func(err error) {
		slog.WarnContext(ctx, "Environment watch ended; reconnecting", "error", err)
	})
}

// follow runs one stream and reports whether it completed a snapshot before ending.
func (i *Inventory) follow(ctx context.Context) (bool, error) {
	pending := map[string]*environmentpb.EnvironmentDescriptor{}
	synced := false
	err := i.environments.Follow(ctx, func(frame *environmentpb.WatchEnvironmentsResponse) error {
		switch frame := frame.GetFrame().(type) {
		case *environmentpb.WatchEnvironmentsResponse_CaughtUp:
			if synced {
				// A checkpoint: upserts and removals since the first caught_up already reached the inventory.
				return nil
			}
			i.replace(pending)
			synced = true
		case *environmentpb.WatchEnvironmentsResponse_Upsert:
			if err := check(frame.Upsert); err != nil {
				return err
			}
			if !synced {
				pending[frame.Upsert.GetUid()] = frame.Upsert
				return nil
			}
			i.put(frame.Upsert)
		case *environmentpb.WatchEnvironmentsResponse_Removed:
			if frame.Removed.GetUid() == "" {
				return errors.New("WatchEnvironments removed an Environment without a UID")
			}
			if !synced {
				delete(pending, frame.Removed.GetUid())
				return nil
			}
			i.remove(frame.Removed.GetUid())
		default:
			return errors.New("unknown WatchEnvironments frame")
		}
		return nil
	})
	return synced, err
}

// check refuses a descriptor without its exact identity.
func check(environment *environmentpb.EnvironmentDescriptor) error {
	if environment.GetName() == "" || environment.GetUid() == "" {
		return errors.New("EnvironmentService returned an Environment without a name and UID")
	}
	return nil
}

// replace installs a complete snapshot and hands the watchers every Sandbox it changed, added or no longer lists.
func (i *Inventory) replace(view map[string]*environmentpb.EnvironmentDescriptor) {
	i.mu.Lock()
	var changed []dispatcher.EnvironmentKey
	for uid, old := range i.current {
		if _, listed := view[uid]; !listed {
			changed = append(changed, key(old))
		}
	}
	for uid, environment := range view {
		if !sameEnvironment(i.current[uid], environment) {
			changed = append(changed, key(environment))
		}
	}
	i.current = view
	handlers := slices.Collect(maps.Values(i.handlers))
	i.mu.Unlock()
	i.markSynced.Do(func() { close(i.synced) })
	notify(handlers, changed...)
}

func (i *Inventory) put(environment *environmentpb.EnvironmentDescriptor) {
	i.mu.Lock()
	i.current[environment.GetUid()] = environment
	handlers := slices.Collect(maps.Values(i.handlers))
	i.mu.Unlock()
	notify(handlers, key(environment))
}

// remove drops one incarnation and notifies watchers of it.
func (i *Inventory) remove(uid string) {
	i.mu.Lock()
	old := i.current[uid]
	delete(i.current, uid)
	handlers := slices.Collect(maps.Values(i.handlers))
	i.mu.Unlock()
	if old != nil {
		notify(handlers, key(old))
	}
}

func notify(handlers []func(dispatcher.EnvironmentKey), keys ...dispatcher.EnvironmentKey) {
	for _, handler := range handlers {
		for _, changed := range keys {
			handler(changed)
		}
	}
}

func key(environment *environmentpb.EnvironmentDescriptor) dispatcher.EnvironmentKey {
	return dispatcher.EnvironmentKey{Name: environment.GetName(), UID: environment.GetUid()}
}

// sameEnvironment compares descriptors apart from when EnvironmentService assembled them.
func sameEnvironment(left, right *environmentpb.EnvironmentDescriptor) bool {
	if left == nil || right == nil {
		return left == right
	}
	left, right = proto.CloneOf(left), proto.CloneOf(right)
	for _, environment := range []*environmentpb.EnvironmentDescriptor{left, right} {
		if state := environment.GetObservedState(); state != nil {
			state.ObservedAt = nil
		}
	}
	return proto.Equal(left, right)
}

// WatchEnvironments hands enqueue every Sandbox already in a completed view, then each later add, update and removal,
// including those a reconnect's snapshot finds.
func (i *Inventory) WatchEnvironments(enqueue func(dispatcher.EnvironmentKey)) (func(), error) {
	i.mu.Lock()
	id := i.next
	i.next++
	i.handlers[id] = enqueue
	existing := make([]dispatcher.EnvironmentKey, 0, len(i.current))
	for _, environment := range i.current {
		existing = append(existing, key(environment))
	}
	i.mu.Unlock()
	notify([]func(dispatcher.EnvironmentKey){enqueue}, existing...)
	return func() {
		i.mu.Lock()
		defer i.mu.Unlock()
		delete(i.handlers, id)
	}, nil
}

func (i *Inventory) WaitSynced(ctx context.Context) bool {
	select {
	case <-i.synced:
		return true
	case <-ctx.Done():
		return false
	}
}

func (i *Inventory) isSynced() bool {
	select {
	case <-i.synced:
		return true
	default:
		return false
	}
}

// LookupEnvironmentName returns the immutable label for attribution only.
// The watched view does not establish liveness or grant access.
func (i *Inventory) LookupEnvironmentName(uid string) (string, bool, error) {
	if !i.isSynced() {
		return "", false, errors.New("Sandbox inventory is not synchronized")
	}
	i.mu.Lock()
	defer i.mu.Unlock()
	environment, found := i.current[uid]
	return environment.GetName(), found, nil
}

func (i *Inventory) GetEnvironmentSnapshot(_ context.Context, name string) (dispatcher.EnvironmentSnapshot, bool, error) {
	if !i.isSynced() {
		return dispatcher.EnvironmentSnapshot{}, false, errors.New("Sandbox inventory is not synchronized")
	}
	i.mu.Lock()
	defer i.mu.Unlock()
	// The watch removes a replaced incarnation before it adds its successor, so at most one entry has this name.
	for _, environment := range i.current {
		if environment.GetName() == name {
			return i.environmentSnapshot(environment), true, nil
		}
	}
	return dispatcher.EnvironmentSnapshot{}, false, nil
}

func (i *Inventory) ListEnvironments(context.Context) ([]dispatcher.EnvironmentSnapshot, error) {
	if !i.isSynced() {
		return nil, errors.New("Sandbox inventory is not synchronized")
	}
	i.mu.Lock()
	defer i.mu.Unlock()
	result := make([]dispatcher.EnvironmentSnapshot, 0, len(i.current))
	for _, environment := range i.current {
		result = append(result, i.environmentSnapshot(environment))
	}
	return result, nil
}

// GetEnvironment reads the exact live Environment, uncached, so authorization never rests on a watched snapshot.
// Only EnvironmentService's NotFound reports absence; any other failure is an error.
func (i *Inventory) GetEnvironment(ctx context.Context, snapshot dispatcher.EnvironmentSnapshot) (*environmentpb.EnvironmentDescriptor, bool, error) {
	if snapshot.Namespace != i.namespace || snapshot.Name == "" || snapshot.UID == "" {
		return nil, false, fmt.Errorf("Environment %q/%q is outside namespace %q or has no UID", snapshot.Namespace, snapshot.Name, i.namespace)
	}
	environment, found, err := i.byUID(ctx, snapshot.UID)
	if found && environment.GetName() != snapshot.Name {
		return nil, false, errors.New("EnvironmentService answered for another Environment")
	}
	return environment, found, err
}

// GetEnvironmentByUID resolves a placement without relying on a watched name
// or using a stale same-name replacement to complete the target.
func (i *Inventory) GetEnvironmentByUID(ctx context.Context, uid string) (dispatcher.EnvironmentSnapshot, bool, error) {
	environment, found, err := i.byUID(ctx, uid)
	if err != nil || !found {
		return dispatcher.EnvironmentSnapshot{}, false, err
	}
	return i.environmentSnapshot(environment), true, nil
}

func (i *Inventory) byUID(ctx context.Context, uid string) (*environmentpb.EnvironmentDescriptor, bool, error) {
	if uid == "" {
		return nil, false, errors.New("Environment UID is required")
	}
	environment, err := i.environments.GetEnvironment(ctx, &environmentpb.GetEnvironmentRequest{EnvironmentUid: uid})
	if status.Code(err) == codes.NotFound {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	if environment.GetName() == "" || environment.GetUid() != uid {
		return nil, false, errors.New("EnvironmentService answered for another Environment")
	}
	return environment, true, nil
}

// EnvironmentExists answers from EnvironmentService, never from the watched view: cached absence cannot end Sessions.
func (i *Inventory) EnvironmentExists(ctx context.Context, environment dispatcher.EnvironmentKey) (bool, error) {
	_, found, err := i.GetEnvironment(ctx, dispatcher.EnvironmentSnapshot{Namespace: i.namespace, Name: environment.Name, UID: environment.UID})
	return found, err
}

// GetExecutionIdentity returns the exact Identity bound to the Sandbox, if still live.
func (i *Inventory) GetExecutionIdentity(ctx context.Context, snapshot dispatcher.EnvironmentSnapshot) (*identitypb.Identity, bool, error) {
	environment, found, err := i.GetEnvironment(ctx, snapshot)
	if err != nil || !found || environment.GetObservedState().GetDeletionRequestedAt() != nil {
		return nil, false, err
	}
	if environment.IdentityName == nil {
		return nil, true, nil
	}
	if environment.GetIdentityUid() == "" {
		return nil, false, nil
	}
	// The binding names an Identity in the Sandbox's namespace, while identities serves the configured policy
	// namespace. Assumption: the two are the same namespace, as staging renders them; name and UID still match exactly.
	name := environment.GetIdentityName()
	uid, found, err := i.identities.GetIdentityUID(ctx, name)
	if err != nil {
		return nil, false, fmt.Errorf("read Sandbox Identity: %w", err)
	}
	if !found {
		return nil, false, nil
	}
	if uid == "" {
		return nil, false, fmt.Errorf("Identity %q has no UID", name)
	}
	if uid != environment.GetIdentityUid() {
		return nil, false, nil
	}
	return &identitypb.Identity{Name: name, Uid: uid}, true, nil
}

// CurrentEnvironmentUIDs lists every Sandbox afresh through EnvironmentService, never the watched view: an older list
// cannot justify a permanent deletion fence.
func (i *Inventory) CurrentEnvironmentUIDs(ctx context.Context) (map[string]struct{}, error) {
	result := map[string]struct{}{}
	request := &environmentpb.ListEnvironmentsRequest{Limit: listPage}
	for {
		page, err := i.environments.ListEnvironments(ctx, request)
		if err != nil {
			return nil, err
		}
		for _, environment := range page.GetItems() {
			if err := check(environment); err != nil {
				return nil, err
			}
			result[environment.GetUid()] = struct{}{}
		}
		if page.GetNextPageToken() == "" {
			return result, nil
		}
		request.PageToken = page.GetNextPageToken()
	}
}

func (i *Inventory) environmentSnapshot(environment *environmentpb.EnvironmentDescriptor) dispatcher.EnvironmentSnapshot {
	state := environment.GetObservedState()
	readiness := state.GetReadiness()
	view := dispatcher.EnvironmentSnapshot{
		Name: environment.GetName(), Namespace: i.namespace, UID: environment.GetUid(),
		Deleting:       state.GetDeletionRequestedAt() != nil,
		WakeOnSend:     environment.GetConfiguration().GetWakeOnSend(),
		WakeGeneration: environment.GetActions().GetWakeGeneration(),
		ManualStop:     state.GetSuspendedBy() == string(observedstate.SuspendedByRequested),
		Incarnation:    state.GetRuntimeIncarnationUid(),
		ReadyDetail:    fmt.Sprintf("Readiness=%s/%s: %s", readiness.GetState(), readiness.GetReason(), readiness.GetDetail()),
	}
	if readiness.GetState() != environmentpb.ReadinessState_READINESS_STATE_READY {
		view.Blocker = "sandbox_not_ready"
		if state.GetOperatingMode() == environmentpb.OperatingMode_OPERATING_MODE_SUSPENDED && state.GetStopStage() == string(observedstate.StopStageStopped) {
			view.Blocker = "sandbox_suspended"
		}
	}
	return view
}
