// Package sandboxinventory is the Dispatcher's view of Sandboxes, read from EnvironmentService: a watched inventory
// for ordinary delivery work, and uncached reads wherever an answer authorizes work or ends a Sandbox's Sessions.
package sandboxinventory

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"sync"
	"time"

	"github.com/agentydragon/ducktape/agentplane/environments/observedstate"
	environmentpb "github.com/agentydragon/ducktape/agentplane/environments/v1"
	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"
	"github.com/agentydragon/ducktape/agentplane/session_dispatcher/dispatcher"
	"github.com/sethvargo/go-retry"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/emptypb"
)

// listPage bounds each ListEnvironments call, every item of which EnvironmentService reads afresh, so a page
// finishes well inside the unary call timeout.
const listPage = 25

// Inventory follows WatchEnvironments as a Sandbox catalog. Like an informer, it keeps the last complete view while
// its stream reconnects, and a new stream's snapshot replaces that view.
type Inventory struct {
	environments environmentpb.EnvironmentServiceClient
	namespace    string
	identities   auth.IdentityUIDReader

	synced     chan struct{}
	markSynced sync.Once

	mu sync.Mutex
	// current holds the latest view by name, empty until the first snapshot completes.
	current  map[string]*environmentpb.EnvironmentDescriptor
	handlers map[int]func(dispatcher.SandboxKey)
	next     int
}

// New reads Environments in namespace through environments and resolves the Identity each one names through
// identities. Run keeps its watched view.
func New(environments environmentpb.EnvironmentServiceClient, namespace string, identities auth.IdentityUIDReader) (*Inventory, error) {
	if environments == nil || namespace == "" || identities == nil {
		return nil, errors.New("EnvironmentService client, namespace and Identity reader are required")
	}
	return &Inventory{
		environments: environments, namespace: namespace, identities: identities,
		synced:  make(chan struct{}),
		current: map[string]*environmentpb.EnvironmentDescriptor{}, handlers: map[int]func(dispatcher.SandboxKey){},
	}, nil
}

// Run follows WatchEnvironments, reconnecting with backoff, until ctx ends.
func (i *Inventory) Run(ctx context.Context) error {
	backoff := retry.WithFullJitter(retry.WithCappedDuration(5*time.Second, retry.NewExponential(100*time.Millisecond)))
	var failures uint64
	for {
		synced, err := i.follow(ctx)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		slog.WarnContext(ctx, "Environment watch ended; reconnecting", "error", err)
		if synced {
			failures = 0
		}
		wait, _ := backoff(failures)
		failures++
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(wait):
		}
	}
}

// follow runs one stream and reports whether it completed a snapshot before ending.
func (i *Inventory) follow(ctx context.Context) (bool, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	stream, err := i.environments.WatchEnvironments(ctx, &emptypb.Empty{})
	if err != nil {
		return false, err
	}
	pending := map[string]*environmentpb.EnvironmentDescriptor{}
	synced := false
	for {
		frame, err := stream.Recv()
		if err != nil {
			return synced, err
		}
		switch frame := frame.GetFrame().(type) {
		case *environmentpb.WatchEnvironmentsResponse_Snapshot:
			if synced {
				return synced, errors.New("WatchEnvironments sent a snapshot chunk after its snapshot completed")
			}
			for _, environment := range frame.Snapshot.GetEnvironments() {
				if err := i.check(environment.GetTarget()); err != nil {
					return synced, err
				}
				pending[environment.GetTarget().GetName()] = environment
			}
		case *environmentpb.WatchEnvironmentsResponse_SnapshotComplete:
			if synced {
				return synced, errors.New("WatchEnvironments completed its snapshot twice")
			}
			i.replace(pending)
			synced = true
		case *environmentpb.WatchEnvironmentsResponse_Upsert:
			if err := i.check(frame.Upsert.GetTarget()); err != nil {
				return synced, err
			}
			if !synced {
				pending[frame.Upsert.GetTarget().GetName()] = frame.Upsert
				continue
			}
			i.put(frame.Upsert)
		case *environmentpb.WatchEnvironmentsResponse_Removed:
			if err := i.check(frame.Removed); err != nil {
				return synced, err
			}
			if !synced {
				if current := pending[frame.Removed.GetName()]; current.GetTarget().GetUid() == frame.Removed.GetUid() {
					delete(pending, frame.Removed.GetName())
				}
				continue
			}
			i.remove(frame.Removed)
		default:
			return synced, errors.New("unknown WatchEnvironments frame")
		}
	}
}

// check refuses a target outside this Dispatcher's namespace or without its exact identity.
func (i *Inventory) check(target *identitypb.EnvironmentTarget) error {
	if target.GetNamespace() != i.namespace || target.GetName() == "" || target.GetUid() == "" {
		return fmt.Errorf("EnvironmentService returned an Environment outside namespace %q or without a name and UID", i.namespace)
	}
	return nil
}

// replace installs a complete snapshot and hands the watchers every Sandbox it changed, added or no longer lists.
func (i *Inventory) replace(view map[string]*environmentpb.EnvironmentDescriptor) {
	i.mu.Lock()
	var changed []dispatcher.SandboxKey
	for name, old := range i.current {
		if current, listed := view[name]; !listed || current.GetTarget().GetUid() != old.GetTarget().GetUid() {
			changed = append(changed, key(old.GetTarget()))
		}
	}
	for name, environment := range view {
		if !sameEnvironment(i.current[name], environment) {
			changed = append(changed, key(environment.GetTarget()))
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
	changed := []dispatcher.SandboxKey{key(environment.GetTarget())}
	if old := i.current[environment.GetTarget().GetName()]; old != nil && old.GetTarget().GetUid() != environment.GetTarget().GetUid() {
		changed = append(changed, key(old.GetTarget()))
	}
	i.current[environment.GetTarget().GetName()] = environment
	handlers := slices.Collect(maps.Values(i.handlers))
	i.mu.Unlock()
	notify(handlers, changed...)
}

// remove drops one incarnation; a same-name successor already in the view stays.
func (i *Inventory) remove(target *identitypb.EnvironmentTarget) {
	i.mu.Lock()
	if current := i.current[target.GetName()]; current.GetTarget().GetUid() == target.GetUid() {
		delete(i.current, target.GetName())
	}
	handlers := slices.Collect(maps.Values(i.handlers))
	i.mu.Unlock()
	notify(handlers, key(target))
}

func notify(handlers []func(dispatcher.SandboxKey), keys ...dispatcher.SandboxKey) {
	for _, handler := range handlers {
		for _, changed := range keys {
			handler(changed)
		}
	}
}

func key(target *identitypb.EnvironmentTarget) dispatcher.SandboxKey {
	return dispatcher.SandboxKey{Name: target.GetName(), UID: target.GetUid()}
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

// WatchSandboxes hands enqueue every Sandbox already in a completed view, then each later add, update and removal,
// including those a reconnect's snapshot finds.
func (i *Inventory) WatchSandboxes(enqueue func(dispatcher.SandboxKey)) (func(), error) {
	i.mu.Lock()
	id := i.next
	i.next++
	i.handlers[id] = enqueue
	existing := make([]dispatcher.SandboxKey, 0, len(i.current))
	for _, environment := range i.current {
		existing = append(existing, key(environment.GetTarget()))
	}
	i.mu.Unlock()
	notify([]func(dispatcher.SandboxKey){enqueue}, existing...)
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

func (i *Inventory) GetSandbox(_ context.Context, name string) (dispatcher.SandboxSnapshot, bool, error) {
	if !i.isSynced() {
		return dispatcher.SandboxSnapshot{}, false, errors.New("Sandbox inventory is not synchronized")
	}
	i.mu.Lock()
	environment := i.current[name]
	i.mu.Unlock()
	if environment == nil {
		return dispatcher.SandboxSnapshot{}, false, nil
	}
	return sandboxSnapshot(environment), true, nil
}

func (i *Inventory) ListSandboxes(context.Context) ([]dispatcher.SandboxSnapshot, error) {
	if !i.isSynced() {
		return nil, errors.New("Sandbox inventory is not synchronized")
	}
	i.mu.Lock()
	defer i.mu.Unlock()
	result := make([]dispatcher.SandboxSnapshot, 0, len(i.current))
	for _, environment := range i.current {
		result = append(result, sandboxSnapshot(environment))
	}
	return result, nil
}

// GetEnvironment reads the exact live Environment, uncached, so authorization never rests on a watched snapshot.
// Only EnvironmentService's NotFound reports absence; any other failure is an error.
func (i *Inventory) GetEnvironment(ctx context.Context, sandbox dispatcher.SandboxSnapshot) (*environmentpb.EnvironmentDescriptor, bool, error) {
	target := &identitypb.EnvironmentTarget{Namespace: sandbox.Namespace, Name: sandbox.Name, Uid: sandbox.UID}
	if err := i.check(target); err != nil {
		return nil, false, err
	}
	environment, err := i.environments.GetEnvironment(ctx, &environmentpb.GetEnvironmentRequest{Target: target})
	if status.Code(err) == codes.NotFound {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	if !proto.Equal(environment.GetTarget(), target) {
		return nil, false, errors.New("EnvironmentService answered for another Environment")
	}
	return environment, true, nil
}

// SandboxExists answers from EnvironmentService, never from the watched view: cached absence cannot end Sessions.
func (i *Inventory) SandboxExists(ctx context.Context, sandbox dispatcher.SandboxKey) (bool, error) {
	_, found, err := i.GetEnvironment(ctx, dispatcher.SandboxSnapshot{Namespace: i.namespace, Name: sandbox.Name, UID: sandbox.UID})
	return found, err
}

// GetExecutionIdentity returns the exact Identity bound to the Sandbox, if still live.
func (i *Inventory) GetExecutionIdentity(ctx context.Context, sandbox dispatcher.SandboxSnapshot) (*identitypb.Identity, bool, error) {
	environment, found, err := i.GetEnvironment(ctx, sandbox)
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

// CurrentSandboxUIDs lists every Sandbox afresh through EnvironmentService, never the watched view: an older list
// cannot justify a permanent deletion fence.
func (i *Inventory) CurrentSandboxUIDs(ctx context.Context) (map[string]struct{}, error) {
	result := map[string]struct{}{}
	request := &environmentpb.ListEnvironmentsRequest{Limit: listPage}
	for {
		page, err := i.environments.ListEnvironments(ctx, request)
		if err != nil {
			return nil, err
		}
		for _, environment := range page.GetItems() {
			if err := i.check(environment.GetTarget()); err != nil {
				return nil, err
			}
			result[environment.GetTarget().GetUid()] = struct{}{}
		}
		if page.GetNextPageToken() == "" {
			return result, nil
		}
		request.PageToken = page.GetNextPageToken()
	}
}

func sandboxSnapshot(environment *environmentpb.EnvironmentDescriptor) dispatcher.SandboxSnapshot {
	target, state := environment.GetTarget(), environment.GetObservedState()
	readiness := state.GetReadiness()
	view := dispatcher.SandboxSnapshot{
		Name: target.GetName(), Namespace: target.GetNamespace(), UID: target.GetUid(),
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
