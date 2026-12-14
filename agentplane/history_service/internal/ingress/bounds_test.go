package ingress

import (
	"context"
	"database/sql"
	"io"
	"log/slog"
	"strings"
	"testing"

	session_ingresspb "github.com/agentydragon/ducktape/agentplane/history_service/api/ingress/session_ingresspb"
	"github.com/agentydragon/ducktape/agentplane/history_service/internal/storage"
	transport "github.com/agentydragon/ducktape/agentplane/net/peertls"
	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"
	"github.com/google/uuid"
	"google.golang.org/grpc"
)

// acknowledgementSink is the server side of a call whose frames the test has already queued.
type acknowledgementSink struct {
	grpc.ServerStream
}

func (acknowledgementSink) Send(*session_ingresspb.Acknowledgement) error { return nil }

func (acknowledgementSink) Recv() (*session_ingresspb.PushFrame, error) { return nil, io.EOF }

// A runner that never pauses keeps the ingress's frame queue non-empty, so only the batch limits bound a
// transaction. Each commit is one transaction, so the distinct transaction IDs on the stored entries count them.
func TestABurstIsCommittedInBoundedBatches(t *testing.T) {
	for name, burst := range map[string]struct {
		count        int
		text         string
		transactions int
	}{
		// 128 entries to a commit; the last 104 commit when the runner closes its side.
		"many-small-entries": {count: 1000, text: "x", transactions: 8},
		// A commit before an entry that would take the batch past 1 MiB: ten of these entries fit.
		"large-entries": {count: 40, text: strings.Repeat("x", 100*1024), transactions: 4},
	} {
		t.Run(name, func(t *testing.T) {
			service, db := newService(t, testSilenceLimit)
			sessionID := uuid.New()
			identity := storage.Identity{Name: "test-runner", UID: uuid.NewString()}
			sandbox := storage.Sandbox{Namespace: testNamespace, Name: "test-runner", UID: uuid.NewString()}
			frames := &frameReader{queue: make(chan received, burst.count+2), done: make(chan struct{})}
			announcement := announce(sessionID, 0, "")
			announcement.GetAnnounce().ExecutionIdentity = &identitypb.Identity{Name: identity.Name, Uid: identity.UID}
			frames.queue <- received{frame: announcement}
			for cursor := uint64(1); cursor <= uint64(burst.count); cursor++ {
				frames.queue <- received{frame: entryFrame(testEntry(cursor, burst.text))}
			}
			frames.queue <- received{err: io.EOF}
			defer frames.stop()
			c := &pushCall{
				history: service.History, silenceLimit: testSilenceLimit, stream: acknowledgementSink{}, frames: frames,
				log: slog.Default(), service: service, revalidate: func(context.Context) error { return nil },
			}
			err := c.failure(c.run(context.Background(), identityPusher{
				writer: storage.IdentityWriter{Identity: identity}, sandbox: sandbox,
			}))
			if err != nil {
				t.Fatal(err)
			}
			assertEntryTransactions(t, db, sessionID, burst.count, burst.transactions)
		})
	}
}

// An unbuffered queue forces an empty read-ahead queue after every frame.
// Only page heartbeats, transaction limits and clean EOF should flush a Sampler batch.
func TestSamplerCommitBoundariesWithNoReadAhead(t *testing.T) {
	for _, tc := range []struct {
		name             string
		count            int
		text             string
		page             int
		wantTransactions int
	}{
		{"page heartbeats", 96, "x", 32, 3},
		{"clean EOF after a partial page", 70, "x", 64, 2},
		{"entry limit", 129, "x", 129, 2},
		{"byte limit", 21, strings.Repeat("x", 100*1024), 21, 3},
	} {
		t.Run(tc.name, func(t *testing.T) {
			service, db := newService(t, testSilenceLimit)
			id := uuid.New()
			if _, err := service.History.BindServiceWriter(t.Context(), id, storage.ServiceWriter{SPIFFEID: transport.CentralSamplerURI}, storage.Sandbox{}, nil); err != nil {
				t.Fatal(err)
			}
			frames := &frameReader{queue: make(chan received), done: make(chan struct{})}
			defer frames.stop()
			go func() {
				send := func(item received) bool {
					select {
					case frames.queue <- item:
						return true
					case <-frames.done:
						return false
					}
				}
				for i := 1; i <= tc.count; i++ {
					if !send(received{frame: entryFrame(testEntry(uint64(i), tc.text))}) {
						return
					}
					if i%tc.page == 0 && !send(received{frame: heartbeat()}) {
						return
					}
				}
				send(received{err: io.EOF})
			}()
			validate := func(context.Context) error { return nil }
			c := &pushCall{frames: frames, stream: acknowledgementSink{}, silenceLimit: callDeadline, revalidate: validate}
			j := &journal{history: service.History, sessionID: id, sampler: true, announce: announce(id, uint64(tc.count), "").GetAnnounce(), revalidate: validate}
			if err := c.receive(t.Context(), j); err != nil {
				t.Fatal(err)
			}
			assertEntryTransactions(t, db, id, tc.count, tc.wantTransactions)
		})
	}
}

func assertEntryTransactions(t *testing.T, db *sql.DB, id uuid.UUID, count, wantTransactions int) {
	t.Helper()
	var stored, transactions int
	err := db.QueryRowContext(t.Context(), "SELECT count(*), count(DISTINCT xmin::text) FROM session_event WHERE session_id = $1", id).
		Scan(&stored, &transactions)
	if err != nil {
		t.Fatal(err)
	}
	if stored != count || transactions != wantTransactions {
		t.Errorf("stored %d entries in %d transactions, want %d in %d", stored, transactions, count, wantTransactions)
	}
}
