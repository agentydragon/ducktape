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
}

// Store is one bbolt file and the durable types kept in it. Each type has exactly one store.
type Store struct {
	Path          string
	Registrations []Registration
}

const (
	// RuntimeStoreFile holds the Runtime's own records on the Runtime volume.
	RuntimeStoreFile = "runtime-resources.db"
	// SessionStoreFile holds the records that move with the state volume's Sessions.
	SessionStoreFile = "session-resources.db"
)

type ownedType struct {
	Registration
	store *bolt.BackingStore
}

type selectiveBacking struct {
	namespace resource.Namespace
	stores    []*bolt.BackingStore
	owners    map[resource.Type]ownedType
}

func (s selectiveBacking) Load(ctx context.Context, handler inmem.LoadHandler) error {
	for _, backing := range s.stores {
		if err := backing.Load(ctx, func(ns resource.Namespace, typ resource.Type, value resource.Resource) error {
			if ns != s.namespace {
				return nil
			}
			owner, ok := s.owners[typ]
			if !ok || owner.store != backing || value.Metadata().Type() != typ {
				return fmt.Errorf("unexpected persisted resource %s/%s", typ, value.Metadata().ID())
			}
			if err := owner.Validate(value); err != nil {
				return fmt.Errorf("invalid persisted %s/%s: %w", typ, value.Metadata().ID(), err)
			}
			return handler(ns, typ, value)
		}); err != nil {
			return err
		}
	}
	return nil
}

func (s selectiveBacking) Put(ctx context.Context, ns resource.Namespace, typ resource.Type, value resource.Resource) error {
	owner, ok := s.owners[typ]
	if !ok {
		return nil
	}
	if err := owner.Validate(value); err != nil {
		return err
	}
	return owner.store.Put(ctx, ns, typ, value)
}

func (s selectiveBacking) Destroy(ctx context.Context, ns resource.Namespace, typ resource.Type, ptr resource.Pointer) error {
	owner, ok := s.owners[typ]
	if !ok {
		return nil
	}
	return owner.store.Destroy(ctx, ns, typ, ptr)
}

type closers []*bolt.BackingStore

func (c closers) Close() error {
	var err error
	for _, backing := range c {
		err = errors.Join(err, backing.Close())
	}
	return err
}

// Open persists each store's registered types in namespace. Process and
// admission state remains in memory and is never restored on startup.
func Open(namespace resource.Namespace, stores ...Store) (state.State, io.Closer, error) {
	selected := selectiveBacking{namespace: namespace, owners: map[resource.Type]ownedType{}}
	opened := closers{}
	for _, s := range stores {
		backing, err := openStore(s.Path)
		if err != nil {
			return nil, nil, errors.Join(err, opened.Close())
		}
		opened = append(opened, backing)
		selected.stores = append(selected.stores, backing)
		for _, registration := range s.Registrations {
			if registration.Type == "" || registration.Validate == nil {
				return nil, nil, errors.Join(errors.New("invalid persistent resource registration"), opened.Close())
			}
			if _, ok := selected.owners[registration.Type]; ok {
				return nil, nil, errors.Join(fmt.Errorf("duplicate persistent resource type %s", registration.Type), opened.Close())
			}
			selected.owners[registration.Type] = ownedType{Registration: registration, store: backing}
		}
	}
	build := func(ns resource.Namespace) state.CoreState {
		if ns == namespace {
			return inmem.NewStateWithOptions(inmem.WithBackingStore(selected))
		}
		return inmem.NewState()
	}
	return state.WrapCore(namespaced.NewState(build)), opened, nil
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
