// Package cosistate configures selective persistence for Runtime COSI resources.
package cosistate

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/cosi-project/runtime/pkg/resource"
	"github.com/cosi-project/runtime/pkg/state"
	"github.com/cosi-project/runtime/pkg/state/impl/inmem"
	"github.com/cosi-project/runtime/pkg/state/impl/namespaced"
	"github.com/cosi-project/runtime/pkg/state/impl/store"
	"github.com/cosi-project/runtime/pkg/state/impl/store/bolt"
	"go.etcd.io/bbolt"
)

// Registration names a durable type and checks its domain invariants on both
// writes and reload. COSI's protobuf registry owns the wire representation.
type Registration struct {
	Type     resource.Type
	Validate func(resource.Resource) error
	// Upgrade rewrites a persisted resource before the direct-format validator
	// sees it. It must return a deep copy when changed.
	Upgrade func(resource.Resource) (resource.Resource, bool, error)
}

// Store is one bbolt file and the durable types kept in it. Each type has exactly one store.
type Store struct {
	Path          string
	Registrations []Registration
}

// SessionStoreFile holds the records that move with the state volume's Sessions.
const SessionStoreFile = "session-resources.db"

type selectiveBacking struct {
	namespace     resource.Namespace
	store         *bolt.BackingStore
	registrations map[resource.Type]Registration
}

type pendingUpgrade struct {
	namespace resource.Namespace
	typ       resource.Type
	value     resource.Resource
}

func (s selectiveBacking) Load(ctx context.Context, handler inmem.LoadHandler) error {
	var pending []pendingUpgrade
	if err := s.store.Load(ctx, func(ns resource.Namespace, typ resource.Type, value resource.Resource) error {
		if ns != s.namespace {
			return nil
		}
		registration, ok := s.registrations[typ]
		if !ok || value.Metadata().Type() != typ {
			return fmt.Errorf("unexpected persisted resource %s/%s", typ, value.Metadata().ID())
		}
		upgraded := value
		changed := false
		if registration.Upgrade != nil {
			var err error
			upgraded, changed, err = registration.Upgrade(value)
			if err != nil {
				return fmt.Errorf("upgrade persisted %s/%s: %w", typ, value.Metadata().ID(), err)
			}
		}
		if upgraded == nil || upgraded.Metadata().Namespace() != ns || upgraded.Metadata().Type() != typ || upgraded.Metadata().ID() != value.Metadata().ID() {
			return fmt.Errorf("upgrade changed persisted resource identity %s/%s", typ, value.Metadata().ID())
		}
		if err := registration.Validate(upgraded); err != nil {
			return fmt.Errorf("invalid persisted %s/%s: %w", typ, upgraded.Metadata().ID(), err)
		}
		if changed {
			// The in-memory load handler retains the resource pointer. Keep the
			// durable write independent of anything that handler does afterward.
			pending = append(pending, pendingUpgrade{namespace: ns, typ: typ, value: upgraded.DeepCopy()})
		}
		return handler(ns, typ, upgraded)
	}); err != nil {
		return err
	}
	// bolt.Load has released its read transaction. Persist only after every
	// resource and load handler succeeded, so malformed state is left untouched.
	for _, upgrade := range pending {
		if err := s.store.Put(ctx, upgrade.namespace, upgrade.typ, upgrade.value); err != nil {
			return fmt.Errorf("write upgraded %s/%s: %w", upgrade.typ, upgrade.value.Metadata().ID(), err)
		}
	}
	return nil
}

func (s selectiveBacking) Put(ctx context.Context, ns resource.Namespace, typ resource.Type, value resource.Resource) error {
	registration, ok := s.registrations[typ]
	if !ok {
		return nil
	}
	if err := registration.Validate(value); err != nil {
		return err
	}
	return s.store.Put(ctx, ns, typ, value)
}

func (s selectiveBacking) Destroy(ctx context.Context, ns resource.Namespace, typ resource.Type, ptr resource.Pointer) error {
	if _, ok := s.registrations[typ]; !ok {
		return nil
	}
	return s.store.Destroy(ctx, ns, typ, ptr)
}

// Open persists the registered types in namespace. Process and admission
// state remain in memory and are never restored on startup.
func Open(namespace resource.Namespace, config Store) (state.State, io.Closer, error) {
	registrations := make(map[resource.Type]Registration, len(config.Registrations))
	for _, registration := range config.Registrations {
		if registration.Type == "" || registration.Validate == nil {
			return nil, nil, errors.New("invalid persistent resource registration")
		}
		if _, ok := registrations[registration.Type]; ok {
			return nil, nil, fmt.Errorf("duplicate persistent resource type %s", registration.Type)
		}
		registrations[registration.Type] = registration
	}
	backing, err := openStore(config.Path)
	if err != nil {
		return nil, nil, err
	}
	selected := selectiveBacking{namespace: namespace, store: backing, registrations: registrations}
	build := func(ns resource.Namespace) state.CoreState {
		if ns == namespace {
			return inmem.NewStateWithOptions(inmem.WithBackingStore(selected))
		}
		return inmem.NewState()
	}
	return state.WrapCore(namespaced.NewState(build)), backing, nil
}

func openStore(path string) (*bolt.BackingStore, error) {
	backing, err := bolt.NewBackingStore(func() (*bbolt.DB, error) {
		// Fail promptly if another Runtime owns this store rather than blocking
		// startup indefinitely. bbolt takes an exclusive lock for its lifetime.
		return bbolt.Open(path, 0o600, &bbolt.Options{Timeout: time.Millisecond})
	}, store.ProtobufMarshaler{})
	if err != nil {
		return nil, err
	}
	directory, err := os.Open(filepath.Dir(path))
	if err == nil {
		err = directory.Sync()
		err = errors.Join(err, directory.Close())
	}
	if err != nil {
		return nil, errors.Join(err, backing.Close())
	}
	return backing, nil
}
