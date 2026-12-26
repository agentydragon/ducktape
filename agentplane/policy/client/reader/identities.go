package reader

import (
	"context"
	"maps"
	"sync/atomic"

	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	"github.com/agentydragon/ducktape/agentplane/policy/client/identitycache"
)

// followView updates each rule index from the shared Identity cache before marking the view current.
func followView(w *Watches, view *identitycache.Cache, replace *[]func([]auth.Identity, bool)) {
	var answered atomic.Bool
	w.synced = append(w.synced, answered.Load)
	w.feeds = append(w.feeds, func(ctx context.Context) {
		for snap := view.Snapshot(); ; {
			identities, err := snap.List()
			for _, apply := range *replace {
				apply(identities, err == nil)
			}
			if err != nil {
				w.health.RecordFailure(Identities, err)
			} else {
				w.health.RecordSuccess(Identities)
				answered.Store(true)
			}
			if snap, err = view.WaitAfter(ctx, snap.Version); err != nil {
				return // WaitAfter fails only when ctx ends.
			}
		}
	})
}

// replaceIdentities makes identities the live Identities.
func (i *Index[R]) replaceIdentities(identities []auth.Identity, current bool) {
	live := make(map[string]string, len(identities))
	namesByUID := make(map[string]string, len(identities))
	for _, identity := range identities {
		namesByUID[identity.UID] = identity.Name
		live[identity.Name] = identity.UID
	}
	i.mu.Lock()
	defer i.mu.Unlock()
	if i.identitiesStale == !current && (!current || maps.Equal(i.identities, live)) {
		return
	}
	i.identitiesStale = !current
	if current {
		i.identities = live
		i.namesByUID = namesByUID
	}
	i.notifyChanged()
}
