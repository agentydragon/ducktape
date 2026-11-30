package reader

import (
	"context"
	"errors"
	"maps"
	"sync/atomic"

	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	"github.com/agentydragon/ducktape/agentplane/policy/identitycache"
	"k8s.io/apimachinery/pkg/types"
)

// watchIdentities makes the Index's Identities follow view, a PolicyService Identity view the caller
// runs. The Index holds what the view lists. While the view is stale it holds no Identity and the
// Identities kind is failing, so the Health is unavailable.
func watchIdentities[R any](w *Watches, index *Index[R], view *identitycache.Cache) error {
	if view == nil {
		return errors.New("reader: an Identity view is required")
	}
	followView(w, index, view)
	return nil
}

// followView keeps the index's Identities equal to the view's, and counts as synced once the view
// first answered.
func followView[R any](w *Watches, index *Index[R], view *identitycache.Cache) {
	var answered atomic.Bool
	w.synced = append(w.synced, answered.Load)
	w.feeds = append(w.feeds, func(ctx context.Context) {
		for {
			// Taken before List, so a change after List wakes the next pass.
			changed := view.Changed()
			if identities, err := view.List(); err != nil {
				index.replaceIdentities(nil)
				w.health.RecordFailure(Identities, err)
			} else {
				index.replaceIdentities(identities)
				w.health.RecordSuccess(Identities)
				answered.Store(true)
			}
			select {
			case <-ctx.Done():
				return
			case <-changed:
			}
		}
	})
}

// replaceIdentities makes identities the live Identities.
func (i *Index[R]) replaceIdentities(identities []auth.Identity) {
	live := make(map[string]types.UID, len(identities))
	for _, identity := range identities {
		live[identity.Name] = types.UID(identity.UID)
	}
	i.mu.Lock()
	defer i.mu.Unlock()
	if maps.Equal(i.identities, live) {
		return
	}
	i.identities = live
	i.notifyChanged()
}
