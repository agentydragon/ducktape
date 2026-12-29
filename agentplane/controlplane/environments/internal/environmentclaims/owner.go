// Package environmentclaims is the Environment Controller's side of the Identity delete rule: an Environment claims the Identity
// incarnation its `spec.identity` names for as long as it names it, so PolicyService refuses to delete the Identity
// meanwhile (agentplane/policy/SPEC.md, "Identity claims").
//
// The claim key is the Environment's own `namespace/name/uid`, plus the binding ID after a rebind. The UID does not exist before the Environment does, so a create
// registers right after the Environment is created and deletes it again if that fails; every other bind registers before
// the object is written.
package environmentclaims

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/environmentapi"
	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	"github.com/agentydragon/ducktape/agentplane/policy/client/identityclaims"
	"golang.org/x/sync/semaphore"
	"k8s.io/apimachinery/pkg/types"
)

// slots is how many binds may run beside each other. A sync takes all of them: no bind overlaps one.
const slots = 1 << 10

// Owner is the Environment Controller's claims on Identities, or nothing at all when `identity_claims` is disabled: a
// disabled Owner makes no call to PolicyService and its methods succeed.
type Owner struct {
	// claims is nil when disabled.
	claims   identityclaims.Claims
	timeout  time.Duration
	interval time.Duration
	// gate keeps a sync from overlapping a bind: PolicyService takes the sync's start fence only after the stream is
	// opened, so a claim registered meanwhile could be swept. Binds hold one slot, a sync holds all.
	gate *semaphore.Weighted

	mu sync.Mutex
	// held is what this process registered, by Environment: it spares a call per reconcile. A sync replaces it with what
	// it sent, and a wrong entry costs a missed bind only until the next sync.
	held map[types.NamespacedName]Binding
}

// Binding is one Environment's claim on the Identity it names.
type Binding struct {
	Environment types.NamespacedName
	Key         string
	Identity    auth.Identity
}

// New returns an Owner that claims through claims. requestTimeout bounds each PolicyService call and a whole sync;
// syncInterval is the period of Sync.
func New(claims identityclaims.Claims, requestTimeout, syncInterval time.Duration) (*Owner, error) {
	if claims == nil || requestTimeout <= 0 || syncInterval <= 0 {
		return nil, errors.New("claims, a positive request timeout and a positive sync interval are required")
	}
	return &Owner{claims: claims, timeout: requestTimeout, interval: syncInterval, gate: semaphore.NewWeighted(slots), held: map[types.NamespacedName]Binding{}}, nil
}

// Disabled returns an Owner that claims nothing.
func Disabled() *Owner { return &Owner{} }

// Enabled is whether claims are made.
func (o *Owner) Enabled() bool { return o.claims != nil }

// SyncInterval is how often Sync should run; zero when disabled.
func (o *Owner) SyncInterval() time.Duration { return o.interval }

// Key is the claim key of one Environment incarnation.
func Key(environment *environmentapi.Environment) string {
	key := fmt.Sprintf("%s/%s/%s", environment.Namespace, environment.Name, environment.UID)
	if ref := environment.Spec.Identity; ref != nil && ref.ClaimID != "" {
		return key + "/" + ref.ClaimID
	}
	return key
}

// Register claims identity for key, before the Environment naming it is written (see the package comment for create).
// Errors wrap identityclaims.ErrIdentityGone or identityclaims.ErrUnavailable; the bind fails closed on any of them.
func (o *Owner) Register(ctx context.Context, identity auth.Identity, key string) error {
	if !o.Enabled() {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, o.timeout)
	defer cancel()
	if err := o.gate.Acquire(ctx, 1); err != nil {
		return fmt.Errorf("%w: waiting for the claim sync: %w", identityclaims.ErrUnavailable, err)
	}
	defer o.gate.Release(1)
	return o.claims.Register(ctx, identity, key)
}

// Release drops the claim after the Environment naming the Identity is gone or no longer names it, or when the write that
// would have named it failed.
func (o *Owner) Release(ctx context.Context, identityUID, key string) error {
	if !o.Enabled() {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, o.timeout)
	defer cancel()
	return o.claims.Release(ctx, identityUID, key)
}

// Hold makes the claim of an existing Environment the one on identity, which the Identity view says is what it names. It
// registers when the Environment is not already held on it and then releases the claim it held before, so a failed
// release is retried by the next call.
func (o *Owner) Hold(ctx context.Context, environment *environmentapi.Environment, identity auth.Identity) error {
	if !o.Enabled() {
		return nil
	}
	name := types.NamespacedName{Namespace: environment.Namespace, Name: environment.Name}
	want := Binding{Environment: name, Key: Key(environment), Identity: identity}
	o.mu.Lock()
	previous, ok := o.held[name]
	o.mu.Unlock()
	if ok && previous == want {
		return nil
	}
	if err := o.Register(ctx, identity, want.Key); err != nil {
		return err
	}
	if ok {
		if err := o.Release(ctx, previous.Identity.UID, previous.Key); err != nil {
			return fmt.Errorf("release the claim on %+v: %w", previous.Identity, err)
		}
	}
	o.mu.Lock()
	o.held[name] = want
	o.mu.Unlock()
	return nil
}

// Drop releases what this process holds for the Environment: it no longer names a live Identity, or is gone.
func (o *Owner) Drop(ctx context.Context, name types.NamespacedName) error {
	if !o.Enabled() {
		return nil
	}
	o.mu.Lock()
	previous, ok := o.held[name]
	o.mu.Unlock()
	if !ok {
		return nil
	}
	if err := o.Release(ctx, previous.Identity.UID, previous.Key); err != nil {
		return err
	}
	o.mu.Lock()
	delete(o.held, name)
	o.mu.Unlock()
	return nil
}

// Sync replaces PolicyService's claims of this owner kind with the bindings list returns, which repairs a crash
// between a register and its commit, a missed release and a claim another replica's sync raced. list runs after the
// sync is opened and must read the Environments from the Kubernetes API, not a cache that can lag a bind.
func (o *Owner) Sync(ctx context.Context, list func(ctx context.Context) ([]Binding, error)) error {
	if !o.Enabled() {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, o.timeout)
	defer cancel()
	if err := o.gate.Acquire(ctx, slots); err != nil {
		return fmt.Errorf("%w: waiting for binds to finish: %w", identityclaims.ErrUnavailable, err)
	}
	defer o.gate.Release(slots)
	var sent []Binding
	gone, err := o.claims.Sync(ctx, func(ctx context.Context) ([]identityclaims.Claim, error) {
		var err error
		if sent, err = list(ctx); err != nil {
			return nil, err
		}
		claims := make([]identityclaims.Claim, 0, len(sent))
		for _, binding := range sent {
			claims = append(claims, identityclaims.Claim{Identity: binding.Identity, Key: binding.Key})
		}
		return claims, nil
	})
	if err != nil {
		return err
	}
	held := make(map[types.NamespacedName]Binding, len(sent))
	for _, binding := range sent {
		held[binding.Environment] = binding
	}
	for _, claim := range gone {
		slog.WarnContext(ctx, "claim sync: the Identity an Environment names died meanwhile", "key", claim.Key, "identity", claim.Identity.Name, "uid", claim.Identity.UID)
		for name, binding := range held {
			if binding.Key == claim.Key {
				delete(held, name)
			}
		}
	}
	o.mu.Lock()
	o.held = held
	o.mu.Unlock()
	return nil
}
