// Package claimstesting is an in-memory identityclaims.Claims for owners' tests. conformance_test.go holds it to the
// answers of the real PolicyService database backend.
package claimstesting

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"

	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	"github.com/agentydragon/ducktape/agentplane/policy/client/identityclaims"
	"github.com/google/uuid"
)

// ErrClaimed is DeleteIdentity's refusal while a claim names the incarnation.
var ErrClaimed = errors.New("identity is claimed")

// Fake is one owner kind's view of PolicyService: Identities that tests create and delete, and that owner's claims.
type Fake struct {
	mu          sync.Mutex
	live        map[string]auth.Identity // by UID
	claims      map[claimID]uint64       // claim -> sequence number it was registered at
	sequence    uint64
	unavailable bool
}

type claimID struct{ uid, key string }

var _ identityclaims.Claims = (*Fake)(nil)

func New() *Fake {
	return &Fake{live: map[string]auth.Identity{}, claims: map[claimID]uint64{}}
}

// CreateIdentity makes a live Identity with a fresh UID.
func (f *Fake) CreateIdentity(name string) auth.Identity {
	f.mu.Lock()
	defer f.mu.Unlock()
	identity := auth.Identity{Name: name, UID: uuid.NewString()}
	f.live[identity.UID] = identity
	return identity
}

// AddIdentity makes an incarnation that exists elsewhere (a test's Identity view) live in the Fake, with its UID.
func (f *Fake) AddIdentity(identity auth.Identity) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.live[identity.UID] = identity
}

// DeleteIdentity kills the incarnation, as PolicyService does unless a claim names it: then it fails with ErrClaimed
// and deletes nothing.
func (f *Fake) DeleteIdentity(identity auth.Identity) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	for id := range f.claims {
		if id.uid == identity.UID {
			return fmt.Errorf("delete Identity %+v: %w by %q", identity, ErrClaimed, id.key)
		}
	}
	delete(f.live, identity.UID)
	return nil
}

// SetUnavailable makes every call fail with identityclaims.ErrUnavailable until it is turned off.
func (f *Fake) SetUnavailable(unavailable bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.unavailable = unavailable
}

// Claims lists the claims held, ordered by Identity UID then key.
func (f *Fake) Claims() []identityclaims.Claim {
	f.mu.Lock()
	defer f.mu.Unlock()
	var claims []identityclaims.Claim
	for id := range f.claims {
		claims = append(claims, identityclaims.Claim{Identity: f.live[id.uid], Key: id.key})
	}
	slices.SortFunc(claims, func(a, b identityclaims.Claim) int {
		return strings.Compare(a.Identity.UID+"/"+a.Key, b.Identity.UID+"/"+b.Key)
	})
	return claims
}

func (f *Fake) check() error {
	if f.unavailable {
		return fmt.Errorf("%w: fake", identityclaims.ErrUnavailable)
	}
	return nil
}

func (f *Fake) Register(_ context.Context, identity auth.Identity, claimKey string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.check(); err != nil {
		return err
	}
	if f.live[identity.UID] != identity {
		return fmt.Errorf("register claim %q on Identity %+v: %w", claimKey, identity, identityclaims.ErrIdentityGone)
	}
	id := claimID{identity.UID, claimKey}
	if _, ok := f.claims[id]; !ok {
		f.sequence++
		f.claims[id] = f.sequence
	}
	return nil
}

func (f *Fake) ClaimedUID(_ context.Context, name, claimKey string) (string, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.check(); err != nil {
		return "", false, err
	}
	for claim := range f.claims {
		if claim.key == claimKey && f.live[claim.uid].Name == name {
			return claim.uid, true, nil
		}
	}
	return "", false, nil
}

func (f *Fake) Release(_ context.Context, identityUID, claimKey string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.check(); err != nil {
		return err
	}
	delete(f.claims, claimID{identityUID, claimKey})
	return nil
}

func (f *Fake) Sync(ctx context.Context, list func(ctx context.Context) ([]identityclaims.Claim, error)) ([]identityclaims.Claim, error) {
	f.mu.Lock()
	if err := f.check(); err != nil {
		f.mu.Unlock()
		return nil, err
	}
	fence := f.sequence
	f.mu.Unlock()
	sent, err := list(ctx)
	if err != nil {
		return nil, fmt.Errorf("list claimed objects: %w", err)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.check(); err != nil {
		return nil, err
	}
	keep := map[claimID]bool{}
	var gone []identityclaims.Claim
	for _, claim := range sent {
		if f.live[claim.Identity.UID] != claim.Identity {
			gone = append(gone, claim)
			continue
		}
		id := claimID{claim.Identity.UID, claim.Key}
		keep[id] = true
		if _, ok := f.claims[id]; !ok {
			f.sequence++
			f.claims[id] = f.sequence
		}
	}
	for id, registered := range f.claims {
		if registered <= fence && !keep[id] {
			delete(f.claims, id)
		}
	}
	return gone, nil
}
