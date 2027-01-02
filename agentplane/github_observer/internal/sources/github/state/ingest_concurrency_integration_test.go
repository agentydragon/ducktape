package state_test

import (
	"crypto/sha256"
	"fmt"
	"sort"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	githubstate "github.com/agentydragon/ducktape/agentplane/github_observer/internal/sources/github/state"
	"github.com/agentydragon/ducktape/agentplane/github_observer/internal/transaction"
	"github.com/google/uuid"
)

type receiveCompletion struct {
	seq        int64
	deliveryID uuid.UUID
}

// Concurrent receives must commit in position order. github_delivery.position is an
// identity column, assigned at INSERT, so without receiptLock serializing allocation
// through commit a later position could commit first. Fanout relies on commit order
// equalling position order: Deliveries selects delivery_position > github_start_position
// and orders by position.
func TestConcurrentReceivesCommitInPositionOrder(t *testing.T) {
	g := newFixture(t)
	const receivers = 8
	var (
		seq       atomic.Int64
		mu        sync.Mutex
		completed []receiveCompletion
		wait      sync.WaitGroup
	)
	for range receivers {
		wait.Add(1)
		go func() {
			defer wait.Done()
			id := uuid.New()
			digest := sha256.Sum256([]byte("push\x00" + id.String()))
			err := transaction.New(g.db).Run(t.Context(), func(tx transaction.Tx) error {
				created, err := githubstate.ReceiveTx(t.Context(), tx, githubstate.Ingest{
					AppID: g.app, InstallationID: g.installation, DeliveryID: id,
					Event: "push", Digest: digest[:], Payload: []byte(`{}`), Fact: []byte(`{}`),
				}, time.Hour)
				if err == nil && !created {
					return fmt.Errorf("delivery %s was not created", id)
				}
				return err
			})
			if err != nil {
				t.Error(err)
				return
			}
			mu.Lock()
			completed = append(completed, receiveCompletion{seq: seq.Add(1), deliveryID: id})
			mu.Unlock()
		}()
	}
	wait.Wait()
	if len(completed) != receivers {
		t.Fatalf("got %d successful receives, want %d", len(completed), receivers)
	}
	rows, err := g.db.QueryContext(t.Context(), `SELECT delivery_id, position FROM github_delivery WHERE app_id = $1 ORDER BY position`, g.app)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	positions := map[uuid.UUID]int64{}
	for rows.Next() {
		var id uuid.UUID
		var position int64
		if err := rows.Scan(&id, &position); err != nil {
			t.Fatal(err)
		}
		positions[id] = position
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	sort.Slice(completed, func(i, j int) bool { return completed[i].seq < completed[j].seq })
	for i := 1; i < len(completed); i++ {
		if positions[completed[i].deliveryID] <= positions[completed[i-1].deliveryID] {
			t.Fatalf("completion order %v has non-increasing positions %v", completed, positions)
		}
	}
}
