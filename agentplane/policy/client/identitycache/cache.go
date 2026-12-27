// Package identitycache keeps a process-local view of Identities from PolicyService.WatchIdentities, so services
// resolve Identities without reading the Identity custom resources themselves.
//
// The view answers only while it is current: a snapshot has completed and the stream is connected, or it broke less
// than the configured grace ago. Otherwise lookups fail with ErrStale and callers refuse, as they would on an API
// server error. Revocation therefore follows watch propagation rather than a read per request.
package identitycache

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"sync"
	"time"

	"github.com/agentydragon/ducktape/agentplane/grpc/streaming"
	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	"github.com/agentydragon/ducktape/agentplane/policy/api/policypb"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// ErrStale means the view cannot vouch for any Identity: it has no complete snapshot, or its stream broke longer
// than the grace ago.
var ErrStale = errors.New("identity view is not current")

type Cache struct {
	policy policypb.PolicyServiceClient
	grace  time.Duration
	now    func() time.Time

	mu sync.Mutex
	// identities is replaced, never edited, once published, so a Snapshot can share it.
	identities map[string]auth.Identity
	byUID      map[string]auth.Identity
	synced     bool
	// brokenAt is when the last stream that had completed a snapshot ended; zero while that stream is live.
	brokenAt time.Time
	// graceEnd runs refreshLocked when the grace after brokenAt runs out and the view turns stale.
	graceEnd *time.Timer
	// version, publishedCurrent and changed describe the last published state; see publishLocked.
	version          uint64
	publishedCurrent bool
	changed          chan struct{}
}

// Snapshot is an immutable point-in-time state of the view. Version is process-local: it starts at 1 and increases
// exactly when the pair (current, identities) changes, including the view turning stale and the first snapshot making
// it current. A reconnect with identical content does not change it. It is never sent on the wire and never
// comparable across processes. The zero Snapshot is stale.
type Snapshot struct {
	Version    uint64
	identities map[string]auth.Identity
	byUID      map[string]auth.Identity
	current    bool
}

// Lookup returns the live, not-deleting Identity of a name, or ErrStale if the view could not vouch for Identities
// when the snapshot was taken.
func (s Snapshot) Lookup(name string) (auth.Identity, bool, error) {
	if !s.current {
		return auth.Identity{}, false, ErrStale
	}
	identity, ok := s.identities[name]
	return identity, ok, nil
}

// LookupUID uses the same immutable view and freshness check as Lookup.
func (s Snapshot) LookupUID(uid string) (auth.Identity, bool, error) {
	if !s.current {
		return auth.Identity{}, false, ErrStale
	}
	identity, ok := s.byUID[uid]
	return identity, ok, nil
}

func (c *Cache) LookupUID(uid string) (auth.Identity, bool, error) {
	return c.Snapshot().LookupUID(uid)
}

// WaitForUID waits for an Identity created through a different service to reach this view.
// A stale view fails immediately, as in LookupUID.
func (c *Cache) WaitForUID(ctx context.Context, uid string) (auth.Identity, error) {
	for snapshot := c.Snapshot(); ; {
		identity, found, err := snapshot.LookupUID(uid)
		if err != nil || found {
			return identity, err
		}
		if snapshot, err = c.WaitAfter(ctx, snapshot.Version); err != nil {
			return auth.Identity{}, err
		}
	}
}

// List returns every live, not-deleting Identity, sorted by name, or ErrStale as Lookup does.
func (s Snapshot) List() ([]auth.Identity, error) {
	if !s.current {
		return nil, ErrStale
	}
	return slices.SortedFunc(maps.Values(s.identities), func(a, b auth.Identity) int { return cmp.Compare(a.Name, b.Name) }), nil
}

// Observation is a condition on one Identity incarnation that WaitFor awaits.
type Observation interface {
	incarnation() (name string, err error)
	satisfiedBy(identity auth.Identity, found bool) bool
}

type created struct{ name, uid string }

func (o created) incarnation() (string, error) {
	if o.uid == "" {
		return "", fmt.Errorf("identitycache: Created(%q) needs a live Identity with a UID", o.name)
	}
	return o.name, nil
}

func (o created) satisfiedBy(identity auth.Identity, found bool) bool {
	return found && identity.UID == o.uid
}

type gone struct{ name, uid string }

func (o gone) incarnation() (string, error) { return o.name, nil }

func (o gone) satisfiedBy(identity auth.Identity, found bool) bool {
	return !found || identity.UID != o.uid
}

// Created holds once the view has a live, not-deleting Identity with this name and UID. An Identity that is deleting
// or has no UID can never hold, and WaitFor rejects it.
func Created(identity *policypb.Identity) Observation {
	live := map[string]auth.Identity{}
	put(live, identity)
	name := identity.GetIdentity().GetName()
	return created{name: name, uid: live[name].UID}
}

// Gone holds once that incarnation is absent from the view: deleted, deleting or replaced by another UID.
func Gone(name, uid string) Observation { return gone{name: name, uid: uid} }

// New returns a view that is stale until Run completes its first snapshot. grace is how long the view keeps
// answering after its stream breaks, covering a PolicyService replica restart and the reconnect.
func New(policy policypb.PolicyServiceClient, grace time.Duration) (*Cache, error) {
	if policy == nil || grace < 0 {
		return nil, errors.New("identitycache: PolicyService client and a non-negative grace are required")
	}
	return &Cache{policy: policy, grace: grace, now: time.Now, identities: map[string]auth.Identity{}, version: 1, changed: make(chan struct{})}, nil
}

// Snapshot returns the view's current state in O(1).
func (c *Cache) Snapshot() Snapshot {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.snapshotLocked()
}

// WaitAfter returns the first Snapshot whose Version exceeds version, or ctx's error if ctx ends first. Bursts
// coalesce, so act on the Snapshot, never on a count of wakeups; the bump may be a change the caller ignores. Start
// from version 0 and pass each returned Version back in.
func (c *Cache) WaitAfter(ctx context.Context, version uint64) (Snapshot, error) {
	for {
		c.mu.Lock()
		snapshot, changed := c.snapshotLocked(), c.changed
		c.mu.Unlock()
		if snapshot.Version > version {
			return snapshot, nil
		}
		select {
		case <-changed:
		case <-ctx.Done():
			return Snapshot{}, ctx.Err()
		}
	}
}

// WaitFor returns once the view satisfies o, or with ctx's error if ctx ends first. A stale view satisfies nothing,
// so WaitFor keeps waiting through staleness, including before the first snapshot completes.
func (c *Cache) WaitFor(ctx context.Context, o Observation) error {
	name, err := o.incarnation()
	if err != nil {
		return err
	}
	for snapshot := c.Snapshot(); ; {
		if identity, found, err := snapshot.Lookup(name); err == nil && o.satisfiedBy(identity, found) {
			return nil
		}
		if snapshot, err = c.WaitAfter(ctx, snapshot.Version); err != nil {
			return err
		}
	}
}

// snapshotLocked is called with mu held.
func (c *Cache) snapshotLocked() Snapshot {
	c.refreshLocked()
	return Snapshot{Version: c.version, identities: c.identities, byUID: c.byUID, current: c.publishedCurrent}
}

// refreshLocked publishes a grace expiry the timer has not delivered yet, so no read answers from a view that has
// already gone stale. Call it before changing what currentLocked reads. Called with mu held.
func (c *Cache) refreshLocked() {
	if c.currentLocked() != c.publishedCurrent {
		c.publishLocked(c.identities)
	}
}

// publishLocked installs identities and the present currency as the view, bumping the version and waking waiters
// only if the pair (current, identities) differs from the last published one. Called with mu held, and with a map
// nobody edits afterwards.
func (c *Cache) publishLocked(identities map[string]auth.Identity) {
	current := c.currentLocked()
	if current == c.publishedCurrent && maps.Equal(identities, c.identities) {
		return
	}
	byUID := make(map[string]auth.Identity, len(identities))
	for _, id := range identities {
		byUID[id.UID] = id
	}
	c.byUID = byUID
	c.identities, c.publishedCurrent = identities, current
	c.version++
	close(c.changed)
	c.changed = make(chan struct{})
}

// WaitCurrent returns once the view can vouch for Identities, that is once its first snapshot has completed, or with
// ctx's error if ctx ends first.
func (c *Cache) WaitCurrent(ctx context.Context) error {
	for snapshot := c.Snapshot(); ; {
		if snapshot.current {
			return nil
		}
		var err error
		if snapshot, err = c.WaitAfter(ctx, snapshot.Version); err != nil {
			return err
		}
	}
}

// Lookup returns the live, not-deleting Identity of a name.
func (c *Cache) Lookup(name string) (auth.Identity, bool, error) {
	return c.Snapshot().Lookup(name)
}

// GetIdentityName checks the UID index. Like GetIdentityUID it reads through
// a current view on a miss, never using a stale view to grant access.
func (c *Cache) GetIdentityName(ctx context.Context, uid string) (string, bool, error) {
	identity, ok, err := c.LookupUID(uid)
	if err != nil || ok {
		return identity.Name, ok, err
	}
	response, err := c.policy.GetIdentity(ctx, &policypb.GetIdentityRequest{Uid: uid})
	if status.Code(err) == codes.NotFound || status.Code(err) == codes.InvalidArgument {
		return "", false, nil
	}
	if err != nil {
		return "", false, fmt.Errorf("identitycache: read Identity UID %q through PolicyService: %w", uid, err)
	}
	fresh := map[string]auth.Identity{}
	put(fresh, response.GetIdentity())
	for _, live := range fresh {
		if live.UID == uid {
			return live.Name, true, nil
		}
	}
	return "", false, nil
}

// GetIdentityUID implements auth.IdentityUIDReader; a stale view returns ErrStale. A name the view lacks is read
// through PolicyService.GetIdentity, so an Identity created moments ago resolves before its watch event arrives.
// Hits never leave the process, and the view still decides revocation: a deleted Identity the view holds stays
// resolvable until its removal arrives, as before.
//
// The read-through exists because a write reaches WatchIdentities asynchronously, and the writer cannot wait for
// another process's view. Moving Identity ownership into Agentplane's database does not remove that need: a writer can
// wait on its own views (Cache.WaitFor), but a create in one service used in another still needs either this
// read-through or a revision that downstream requests carry.
func (c *Cache) GetIdentityUID(ctx context.Context, name string) (string, bool, error) {
	identity, ok, err := c.Lookup(name)
	if err != nil || ok {
		return identity.UID, ok, err
	}
	response, err := c.policy.GetIdentity(ctx, &policypb.GetIdentityRequest{Name: name})
	if status.Code(err) == codes.NotFound {
		return "", false, nil
	}
	if err != nil {
		return "", false, fmt.Errorf("identitycache: read Identity %q through PolicyService: %w", name, err)
	}
	fresh := map[string]auth.Identity{}
	put(fresh, response.GetIdentity())
	identity, ok = fresh[name]
	return identity.UID, ok, nil
}

// List returns every live, not-deleting Identity, sorted by name.
func (c *Cache) List() ([]auth.Identity, error) {
	return c.Snapshot().List()
}

func (c *Cache) currentLocked() bool {
	return c.synced && (c.brokenAt.IsZero() || c.now().Sub(c.brokenAt) < c.grace)
}

// Run follows WatchIdentities, reconnecting with backoff, until ctx ends.
func (c *Cache) Run(ctx context.Context) error {
	return streaming.FollowSnapshots(ctx, c.follow, func(err error) {
		slog.WarnContext(ctx, "Identity watch ended; reconnecting", "error", err)
	})
}

// follow runs one stream and reports whether it completed a snapshot before ending.
func (c *Cache) follow(ctx context.Context) (bool, error) {
	stream, err := c.policy.WatchIdentities(ctx, &policypb.WatchIdentitiesRequest{})
	if err != nil {
		return false, err
	}
	pending := map[string]auth.Identity{}
	synced := false
	defer func() {
		if synced {
			c.mu.Lock()
			defer c.mu.Unlock()
			c.refreshLocked()
			c.brokenAt = c.now()
			c.graceEnd = time.AfterFunc(c.grace, func() { c.Snapshot() })
			c.refreshLocked()
		}
	}()
	for {
		frame, err := stream.Recv()
		if err != nil {
			return synced, err
		}
		switch frame := frame.GetFrame().(type) {
		case *policypb.WatchIdentitiesResponse_CaughtUp:
			if synced {
				// A checkpoint: upserts and removals since the first caught_up already reached the view.
				continue
			}
			c.mu.Lock()
			c.refreshLocked()
			c.synced, c.brokenAt = true, time.Time{}
			if c.graceEnd != nil {
				c.graceEnd.Stop()
			}
			c.publishLocked(pending)
			c.mu.Unlock()
			synced = true
		case *policypb.WatchIdentitiesResponse_Upsert:
			c.apply(synced, pending, func(view map[string]auth.Identity) { put(view, frame.Upsert) })
		case *policypb.WatchIdentitiesResponse_Removed:
			c.apply(synced, pending, func(view map[string]auth.Identity) { remove(view, frame.Removed) })
		default:
			return synced, errors.New("identitycache: unknown WatchIdentities frame")
		}
	}
}

// apply edits a copy of the live view once this stream's snapshot completed, else the snapshot being assembled.
func (c *Cache) apply(synced bool, pending map[string]auth.Identity, edit func(map[string]auth.Identity)) {
	if !synced {
		edit(pending)
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.refreshLocked()
	edited := maps.Clone(c.identities)
	edit(edited)
	c.publishLocked(edited)
}

func put(view map[string]auth.Identity, identity *policypb.Identity) {
	meta := identity.GetIdentity()
	if meta.GetUid() == "" || identity.GetDeletionTimestamp() != nil {
		delete(view, meta.GetName())
		return
	}
	view[meta.GetName()] = auth.Identity{Name: meta.GetName(), UID: meta.GetUid()}
}

func remove(view map[string]auth.Identity, removed *policypb.PolicyResourceIdentity) {
	// A removal names one incarnation; a successor of the same name may already be in the view.
	if current, ok := view[removed.GetName()]; ok && current.UID == removed.GetUid() {
		delete(view, removed.GetName())
	}
}
