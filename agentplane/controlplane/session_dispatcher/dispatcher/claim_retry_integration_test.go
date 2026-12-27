package dispatcher

import (
	"context"
	"fmt"
	"strconv"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/internal/store"
	sessionpb "github.com/agentydragon/ducktape/agentplane/proto/session"
)

func TestFailedClaimAloneSchedulesDelivery(t *testing.T) {
	for _, opening := range []bool{true, false} {
		t.Run(fmt.Sprint(opening), func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			queueStore := testStore(t, 3)
			const id = "test-claim-retry-session"
			environment := EnvironmentSnapshot{Name: "test-claim-retry-sandbox", Namespace: "test-namespace", UID: environmentUID}
			var command *store.Dispatch
			var err error
			if opening {
				_, err = createSession(queueStore, ctx, id, environment.Name, environment.UID, &sessionpb.SessionSpec{}, nil)
			} else {
				command, err = enqueueWithSession(t, queueStore, ctx, id, environment.Name, environment.UID, input("test-claim-retry-command", "test input"))
			}
			if err != nil {
				t.Fatal(err)
			}
			session, err := queueStore.GetSession(ctx, id)
			if err != nil {
				t.Fatal(err)
			}
			owner, err := queueStore.AcquireSessionLease(ctx, id)
			if err != nil {
				t.Fatal(err)
			}
			table, state := "dispatch", int32(store.DeliveringState)
			if opening {
				table, state = "session", int32(store.SessionInProgressState)
			}
			if _, err := queueStore.DB.ExecContext(ctx, `CREATE SEQUENCE test_claim_attempt;
   CREATE FUNCTION test_claim_once() RETURNS trigger LANGUAGE plpgsql AS $$
   BEGIN IF nextval('test_claim_attempt')=1 THEN RAISE EXCEPTION 'test transient claim error' USING ERRCODE='40001'; END IF; RETURN NEW; END $$;
   CREATE TRIGGER test_claim_once BEFORE UPDATE ON `+table+` FOR EACH ROW
   WHEN (OLD.state_value IS DISTINCT FROM NEW.state_value AND NEW.state_value=`+strconv.FormatInt(int64(state), 10)+`) EXECUTE FUNCTION test_claim_once()`); err != nil {
				t.Fatal(err)
			}
			runtime := &acceptingRuntime{calls: make(chan string, 1)}
			worker := &DeliveryWorker{Store: queueStore, Catalog: testCatalog{environment: environment}, Delivery: runtime, Wake: testWake{}}
			worker.init()
			defer worker.queue.ShutDown()
			// No listener, resync or explicit enqueue runs in this test. Only the failed
			// claim can schedule the work that runQueue must eventually deliver.
			var progressed bool
			if opening {
				progressed = worker.deliverSession(ctx, session, environment, *owner)
			} else {
				progressed = worker.deliverCommand(ctx, command, environment, *owner, session)
			}
			if progressed {
				t.Fatal("injected claim error advanced work")
			}
			if err := queueStore.ReleaseSessionLease(ctx, *owner); err != nil {
				t.Fatal(err)
			}
			done := make(chan struct{})
			go func() { defer close(done); worker.runQueue(ctx) }()
			defer func() { cancel(); worker.queue.ShutDown(); <-done }()
			expected := "opening:" + id
			if !opening {
				expected = command.CommandID
			}
			select {
			case got := <-runtime.calls:
				if got != expected {
					t.Fatalf("delivered %s, want %s", got, expected)
				}
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
		})
	}
}
