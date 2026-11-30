package rpc

import (
	"context"
	"errors"
	"log/slog"
	"maps"
	"strings"
	"time"

	policypb "github.com/agentydragon/ducktape/agentplane/policy/v1"
	"github.com/agentydragon/ducktape/agentplane/policy_controller/internal/identitystore"
	"github.com/google/uuid"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"k8s.io/apimachinery/pkg/util/sets"
	"k8s.io/apimachinery/pkg/util/validation"
)

// databaseIdentities keeps the Identity record in the Policy Controller's database: the PolicyService of
// `identity_store: database`. Watches wake on the database's NOTIFY and on a recheck ticker, and re-read.
type databaseIdentities struct {
	store     *identitystore.Store
	namespace string
}

func databaseRecord(record identitystore.Record) identityRecord {
	return identityRecord{
		Name: record.Name, UID: record.UID.String(), Description: record.Description,
		Declared: record.Declaration != nil, Revision: &record.Revision,
	}
}

// run has nothing to run: the store's listener is the store's.
func (*databaseIdentities) run(context.Context) {}

func (d *databaseIdentities) ready() bool {
	ctx, cancel := context.WithTimeout(context.Background(), writeTimeout)
	defer cancel()
	return d.store.Ready(ctx) == nil
}

func (d *databaseIdentities) get(ctx context.Context, name string) (identityRecord, bool, error) {
	record, err := d.store.Get(ctx, name)
	if errors.Is(err, identitystore.ErrNotFound) {
		return identityRecord{}, false, nil
	}
	if err != nil {
		return identityRecord{}, false, err
	}
	return databaseRecord(record), true, nil
}

func (d *databaseIdentities) GetIdentityUID(ctx context.Context, name string) (string, bool, error) {
	record, found, err := d.get(ctx, name)
	return record.UID, found, err
}

func unavailableIdentity(ctx context.Context, operation string, err error) error {
	if ctx.Err() != nil {
		return status.FromContextError(ctx.Err()).Err()
	}
	slog.ErrorContext(ctx, "PolicyService Identity "+operation+" failed", "error", err)
	return status.Error(codes.Unavailable, "Identity could not be "+operation)
}

func (d *databaseIdentities) create(ctx context.Context, name, description string, keyed *identityKeyed) (identityRecord, error) {
	var request *identitystore.Keyed
	if keyed != nil {
		request = &identitystore.Keyed{Key: keyed.Key, Digest: keyed.Digest}
	}
	record, err := d.store.Create(ctx, name, description, request)
	switch {
	case errors.Is(err, identitystore.ErrNameTaken):
		return identityRecord{}, status.Error(codes.AlreadyExists, "an Identity of that name exists")
	case errors.Is(err, identitystore.ErrKeyConflict):
		return identityRecord{}, status.Error(codes.AlreadyExists, "this idempotency_key created another Identity request")
	case errors.Is(err, identitystore.ErrKeyDeleted):
		return identityRecord{}, status.Error(codes.AlreadyExists, "this idempotency_key's Identity was deleted")
	case err != nil:
		return identityRecord{}, unavailableIdentity(ctx, "created", err)
	}
	return databaseRecord(record), nil
}

func (*databaseIdentities) protected(record identityRecord) error {
	if record.Declared {
		return status.Error(codes.FailedPrecondition, "Identity is declared; its declaration deletes it")
	}
	return nil
}

func (d *databaseIdentities) remove(ctx context.Context, record identityRecord, validateOnly bool) (*int64, error) {
	uid, err := uuid.Parse(record.UID)
	if err != nil {
		return nil, status.Error(codes.Internal, "Identity UID is invalid")
	}
	revision, err := d.store.Delete(ctx, record.Name, uid, validateOnly)
	var claimed *identitystore.ClaimedError
	switch {
	case errors.As(err, &claimed):
		return nil, claimedRefusal(claimed)
	case errors.Is(err, identitystore.ErrNotFound):
		return nil, status.Error(codes.NotFound, "Identity not found")
	case errors.Is(err, identitystore.ErrChanged):
		return nil, status.Error(codes.Aborted, "Identity changed; refresh the identities view")
	case errors.Is(err, identitystore.ErrDeclared):
		return nil, status.Error(codes.FailedPrecondition, "Identity is declared; its declaration deletes it")
	case err != nil:
		return nil, unavailableIdentity(ctx, "deleted", err)
	case validateOnly:
		return nil, nil
	}
	return &revision, nil
}

func (d *databaseIdentities) declare(ctx context.Context, name, description, declaration string) (identityRecord, error) {
	if name == "" || description == "" || declaration == "" {
		return identityRecord{}, status.Error(codes.InvalidArgument, "Identity name, description and declaration are required")
	}
	if errs := validation.IsDNS1123Subdomain(name); len(errs) > 0 {
		return identityRecord{}, status.Error(codes.InvalidArgument, "Identity name must be a DNS subdomain: "+strings.Join(errs, "; "))
	}
	record, err := d.store.Declare(ctx, name, description, declaration)
	if errors.Is(err, identitystore.ErrNotDeclaredBy) {
		return identityRecord{}, status.Error(codes.FailedPrecondition, "an Identity of that name exists and this declaration does not own it")
	}
	if err != nil {
		return identityRecord{}, unavailableIdentity(ctx, "declared", err)
	}
	return databaseRecord(record), nil
}

func (d *databaseIdentities) withdraw(ctx context.Context, name, uid, declaration string) (*int64, error) {
	if name == "" || uid == "" || declaration == "" {
		return nil, status.Error(codes.InvalidArgument, "Identity name, UID and declaration are required")
	}
	parsed, err := uuid.Parse(uid)
	if err != nil {
		return nil, status.Error(codes.InvalidArgument, "Identity UID must be a UUID")
	}
	revision, err := d.store.Withdraw(ctx, name, parsed, declaration)
	var claimed *identitystore.ClaimedError
	switch {
	case errors.As(err, &claimed):
		return nil, claimedRefusal(claimed)
	case errors.Is(err, identitystore.ErrChanged):
		return nil, status.Error(codes.FailedPrecondition, "Identity is another incarnation than the one named")
	case errors.Is(err, identitystore.ErrNotDeclaredBy):
		return nil, status.Error(codes.FailedPrecondition, "this declaration does not own the Identity")
	case err != nil:
		return nil, unavailableIdentity(ctx, "withdrawn", err)
	}
	return revision, nil
}

func (d *databaseIdentities) liveUIDs(ctx context.Context) (sets.Set[string], error) {
	snapshot, err := d.store.Snapshot(ctx, nil)
	if err != nil {
		return nil, err
	}
	live := sets.New[string]()
	for _, record := range snapshot.Live {
		live.Insert(record.UID.String())
	}
	return live, nil
}

// identityView is one WatchIdentities stream's reads of the database. Only follow's goroutine uses it.
type identityView struct {
	ctx       context.Context
	store     *identitystore.Store
	namespace string
	// revision is the record-set revision of the last read, current its result; unread until current is set.
	revision int64
	current  map[string]*policypb.Identity
	// held are the incarnations current holds; deletions are the revisions at which the held ones that the last read
	// no longer found were deleted, by UID.
	held      []uuid.UUID
	deletions map[string]int64
}

// read returns the Identities by name. While the revision has not moved since the last read, that read still stands.
func (v *identityView) read() (map[string]*policypb.Identity, error) {
	if v.current != nil {
		if revision, err := v.store.Revision(v.ctx); err != nil {
			return nil, status.Error(codes.Unavailable, "Identities are unavailable; reconnect for a snapshot")
		} else if revision == v.revision {
			return v.current, nil
		}
	}
	snapshot, err := v.store.Snapshot(v.ctx, v.held)
	if err != nil {
		if v.ctx.Err() != nil {
			return nil, status.FromContextError(v.ctx.Err()).Err()
		}
		slog.WarnContext(v.ctx, "PolicyService Identity watch read failed", "error", err)
		return nil, status.Error(codes.Unavailable, "Identities are unavailable; reconnect for a snapshot")
	}
	current := make(map[string]*policypb.Identity, len(snapshot.Live))
	v.held = v.held[:0]
	for _, record := range snapshot.Live {
		current[record.Name] = identityMessage(databaseRecord(record), v.namespace)
		v.held = append(v.held, record.UID)
	}
	v.deletions = map[string]int64{}
	for uid, revision := range snapshot.Deleted {
		v.deletions[uid.String()] = revision
	}
	v.revision, v.current = snapshot.Revision, current
	return maps.Clone(current), nil
}

func (d *databaseIdentities) watch(stream grpc.ServerStreamingServer[policypb.WatchIdentitiesResponse]) error {
	ctx := stream.Context()
	// Subscribed before the first read, so no change between that read and the wait is missed.
	changes, unsubscribe, err := d.store.Subscribe()
	if err != nil {
		return status.Error(codes.Internal, "policy watch could not subscribe")
	}
	defer unsubscribe()
	// A NOTIFY lost in a way the listener cannot see is recovered by the next tick's re-read.
	wake := make(chan struct{}, 1)
	signal := func() {
		select {
		case wake <- struct{}{}:
		default:
		}
	}
	ticker := time.NewTicker(recheckInterval)
	defer ticker.Stop()
	go func() {
		for {
			select {
			case <-ctx.Done():
				return
			case <-changes:
			case <-ticker.C:
			}
			signal()
		}
	}()
	view := &identityView{ctx: ctx, store: d.store, namespace: d.namespace}
	return follow(ctx, wake, view.read, func(frame *policypb.WatchIdentitiesResponse) error { return send(ctx, stream, frame) }, view.frames())
}

// frames are the stream's frames: a snapshot_complete carries the revision of the snapshot, an upsert its Identity's
// revision, a removed the revision at which that incarnation was deleted.
func (v *identityView) frames() watchFrames[*policypb.Identity, policypb.WatchIdentitiesResponse] {
	return identityFrames(
		func(item *policypb.Identity) *int64 { return item.Revision },
		func() *int64 { revision := v.revision; return &revision },
		func(id *policypb.PolicyResourceIdentity) *int64 {
			if revision, ok := v.deletions[id.GetUid()]; ok {
				return &revision
			}
			return nil
		},
	)
}
