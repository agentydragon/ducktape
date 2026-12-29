package dispatcher

import (
	"context"
	"errors"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	dispatcherpb "github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/api/session_dispatcherpb"
	"github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/internal/store"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	"github.com/agentydragon/ducktape/agentplane/postgres/wakeups"
	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"
	"github.com/agentydragon/ducktape/agentplane/testing/postgres"
	testwakeups "github.com/agentydragon/ducktape/agentplane/testing/wakeups"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"k8s.io/apimachinery/pkg/util/sets"
)

type versionWatch struct {
	stream *channelWatch
	done   chan error
	cancel context.CancelFunc
}

func startVersionWatch(t *testing.T, ctx context.Context, queueStore *store.Store, hub *wakeups.Hub, filter *dispatcherpb.DispatchFilter, token string) *versionWatch {
	t.Helper()
	ctx, cancel := context.WithCancel(ctx)
	watch := &versionWatch{stream: &channelWatch{ctx: ctx, frames: make(chan *dispatcherpb.WatchDispatchesResponse, 32)}, done: make(chan error, 1), cancel: cancel}
	service := &Service{Store: queueStore, Hub: hub, DispatcherServices: sets.New(peertls.AppURI), WatchLease: time.Minute}
	go func() {
		watch.done <- service.WatchDispatches(&dispatcherpb.WatchDispatchesRequest{Filter: filter, ResumeToken: token}, watch.stream)
	}()
	t.Cleanup(cancel)
	return watch
}

func (w *versionWatch) next(t *testing.T) *dispatcherpb.WatchDispatchesResponse {
	t.Helper()
	select {
	case frame := <-w.stream.frames:
		if frame.GetResumeToken() == "" {
			t.Fatal("watch frame has no resume token")
		}
		return frame
	case err := <-w.done:
		t.Fatalf("watch ended before expected frame: %v", err)
	case <-time.After(5 * time.Second):
		t.Fatal("watch did not produce expected frame")
	}
	return nil
}

func (w *versionWatch) stop(t *testing.T) {
	t.Helper()
	w.cancel()
	select {
	case err := <-w.done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("watch shutdown: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("watch did not stop")
	}
}

func testSessionDispatchFilter(session string, ids ...string) *dispatcherpb.DispatchFilter {
	return &dispatcherpb.DispatchFilter{Scope: &dispatcherpb.DispatchFilter_SessionId{SessionId: session}, CommandIds: ids}
}

func TestVersionWatchResumesAfterDisconnectAndServiceRestart(t *testing.T) {
	ctx := admitted(t)
	queueStore, databaseURL := testStoreWithURL(t, 5)
	filter := testSessionDispatchFilter("test-resume-session")
	for _, id := range []string{"test-resume-a", "test-resume-b", "test-resume-c"} {
		if _, err := enqueueWithSession(t, queueStore, ctx, filter.GetSessionId(), "test-resume-environment", environmentUID, input(id, "test-input")); err != nil {
			t.Fatal(err)
		}
	}
	hub := testwakeups.NewHub(t, databaseURL, store.NotifyChannel)
	watch := startVersionWatch(t, ctx, queueStore, hub, filter, "")
	first := watch.next(t)
	if first.GetDispatch().GetCommandId() != "test-resume-a" {
		t.Fatalf("first receipt: %v", first)
	}
	// Disconnect after a receipt, before acknowledging the snapshot checkpoint. A new
	// process must resume from this frame without skipping the rest of the snapshot.
	watch.stop(t)
	resumed := startVersionWatch(t, ctx, store.NewIsolatedStoreForTest(queueStore.DB, 5), testwakeups.NewHub(t, databaseURL, store.NotifyChannel), filter, first.GetResumeToken())
	for _, id := range []string{"test-resume-b", "test-resume-c"} {
		if got := resumed.next(t).GetDispatch().GetCommandId(); got != id {
			t.Fatalf("resumed receipt = %s, want %s", got, id)
		}
	}
	checkpoint := resumed.next(t)
	if checkpoint.GetCaughtUp() == nil {
		t.Fatal("resumed snapshot has no checkpoint")
	}
	resumed.stop(t)
	if _, err := queueStore.CancelForCaller(ctx, "test-resume-b", testStoreCaller()); err != nil {
		t.Fatal(err)
	}
	if err := queueStore.EndEnvironment(ctx, environmentUID); err != nil {
		t.Fatal(err)
	}
	// The replacement service reads terminal changes from the retained Session.
	restarted := startVersionWatch(t, ctx, store.NewIsolatedStoreForTest(queueStore.DB, 5), testwakeups.NewHub(t, databaseURL, store.NotifyChannel), filter, checkpoint.GetResumeToken())
	var ids []string
	var deletionToken string
	for {
		frame := restarted.next(t)
		if frame.GetCaughtUp() != nil {
			deletionToken = frame.GetResumeToken()
			break
		}
		row := frame.GetDispatch()
		ids = append(ids, row.GetCommandId())
		if row.GetEnvironmentUid() != environmentUID {
			t.Fatalf("retained receipt lost its exact Environment: %v", row)
		}
		want := dispatcherpb.DeliveryState_DELIVERY_STATE_QUEUED_IN_DISPATCHER
		if row.GetCommandId() == "test-resume-b" {
			want = dispatcherpb.DeliveryState_DELIVERY_STATE_CANCELLED_IN_DISPATCHER
		}
		if row.GetState() != want {
			t.Fatalf("retained receipt: %v", row)
		}
	}
	slices.Sort(ids)
	if !slices.Equal(ids, []string{"test-resume-a", "test-resume-b", "test-resume-c"}) {
		t.Fatalf("deletion replay = %v", ids)
	}
	restarted.stop(t)
	// A caught-up deletion checkpoint resumes empty even on another replica.
	empty := startVersionWatch(t, ctx, queueStore, hub, filter, deletionToken)
	if empty.next(t).GetCaughtUp() == nil {
		t.Fatal("deletions replayed after their checkpoint")
	}
	empty.stop(t)
	// A same-name replacement must not enter the original Environment's list or watch.
	const replacementUID = "00000000-0000-4000-8000-000000000002"
	if _, err := enqueueWithSession(t, queueStore, ctx, "test-replacement", "test-resume-environment", replacementUID, input("test-replacement-command", "test-input")); err != nil {
		t.Fatal(err)
	}
	original := &dispatcherpb.DispatchFilter{Scope: &dispatcherpb.DispatchFilter_EnvironmentUid{EnvironmentUid: environmentUID}}
	rows, err := queueStore.ListDispatchesForCaller(ctx, original, testStoreCaller())
	if err != nil || len(rows) != 3 {
		t.Fatalf("original Environment list: %v, %v", rows, err)
	}
	for _, row := range rows {
		if row.GetEnvironmentUid() != environmentUID {
			t.Fatalf("unexpected Environment in original list: %v", row)
		}
	}
	fresh := startVersionWatch(t, ctx, queueStore, hub, original, "")
	for range 3 {
		if row := fresh.next(t).GetDispatch(); row == nil || row.GetEnvironmentUid() != environmentUID {
			t.Fatalf("fresh Environment snapshot omitted retained deletion: %v", row)
		}
	}
	if fresh.next(t).GetCaughtUp() == nil {
		t.Fatal("fresh deletion snapshot missing checkpoint")
	}
	fresh.stop(t)
}

func TestWatchRequestedCommandAndResumeAfterReceiptUpdate(t *testing.T) {
	ctx := admitted(t)
	queueStore, databaseURL := testStoreWithURL(t, 5)
	cmd := input("test-filtered-command", "stored before delivery")
	filter := testSessionDispatchFilter("test-filtered-session", cmd.GetCommandId())
	if _, err := enqueueWithSession(t, queueStore, ctx, filter.GetSessionId(), "test-filtered-environment", environmentUID, cmd); err != nil {
		t.Fatal(err)
	}
	hub := testwakeups.NewHub(t, databaseURL, store.NotifyChannel)
	summary := startVersionWatch(t, ctx, queueStore, hub, filter, "")
	if got := summary.next(t).GetDispatch(); got.GetCommandId() != cmd.GetCommandId() || got.GetCommand() != nil {
		t.Fatalf("summary watch: %v", got)
	}
	token := summary.next(t).GetResumeToken()
	summary.stop(t)
	if _, err := queueStore.Settle(ctx, cmd.GetCommandId(), claimSessionOwner(t, queueStore, filter.GetSessionId()), []dispatcherpb.DeliveryState{store.QueueState}, store.FailedState, "runner failed", nil); err != nil {
		t.Fatal("update receipt:", err)
	}
	resumed := startVersionWatch(t, ctx, queueStore, hub, filter, token)
	if got := resumed.next(t).GetDispatch(); got.GetCommandId() != cmd.GetCommandId() || got.GetCommand() != nil || got.GetState() != dispatcherpb.DeliveryState_DELIVERY_STATE_FAILED || got.GetReason() != "runner failed" {
		t.Fatalf("resumed receipt update: %v", got)
	}
	resumed.stop(t)
}

func TestVersionWatchResumesOnlyChangedRowsAndRejectsDifferentFilter(t *testing.T) {
	ctx := admitted(t)
	queueStore, databaseURL := testStoreWithURL(t, 5)
	filter := testSessionDispatchFilter("test-delta-session", "test-delta-a", "test-delta-b")
	for _, id := range filter.GetCommandIds() {
		if _, err := enqueueWithSession(t, queueStore, ctx, filter.GetSessionId(), "test-delta-environment", environmentUID, input(id, "test-input")); err != nil {
			t.Fatal(err)
		}
	}
	hub := testwakeups.NewHub(t, databaseURL, store.NotifyChannel)
	watch := startVersionWatch(t, ctx, queueStore, hub, filter, "")
	watch.next(t)
	watch.next(t)
	token := watch.next(t).GetResumeToken()
	watch.stop(t)
	if _, err := queueStore.CancelForCaller(ctx, "test-delta-b", testStoreCaller()); err != nil {
		t.Fatal(err)
	}
	// Command IDs form a set: reordering and duplicates keep the same digest.
	canonical := testSessionDispatchFilter(filter.GetSessionId(), "test-delta-b", "test-delta-a", "test-delta-a")
	resumed := startVersionWatch(t, ctx, queueStore, hub, canonical, token)
	if row := resumed.next(t).GetDispatch(); row.GetCommandId() != "test-delta-b" || row.GetState() != dispatcherpb.DeliveryState_DELIVERY_STATE_CANCELLED_IN_DISPATCHER {
		t.Fatalf("incremental watch: %v", row)
	}
	if resumed.next(t).GetCaughtUp() == nil {
		t.Fatal("unchanged row replayed")
	}
	resumed.stop(t)
	service := &Service{Store: queueStore, Hub: hub, DispatcherServices: sets.New(peertls.AppURI), WatchLease: time.Minute}
	err := service.WatchDispatches(&dispatcherpb.WatchDispatchesRequest{Filter: testSessionDispatchFilter("test-different-session"), ResumeToken: token}, &collectedWatch{ctx: ctx})
	if status.Code(err) != codes.InvalidArgument {
		t.Fatalf("different filter: %v", err)
	}
	// The token carries no authority: applying the same position as another Identity
	// still filters every live and retained row by the current caller's retained owner.
	batch, err := queueStore.ReadDispatchChanges(ctx, filter, store.IdentityCaller{Identity: &identitypb.Identity{Name: "test-stranger", Uid: environmentUID}}, 0, false)
	if err != nil || len(batch.Changes) != 0 {
		t.Fatalf("position conferred authority: %+v %v", batch, err)
	}
}

// pausedCheckpointWatch holds a send after the snapshot transaction has committed.
// Writers and pruning must proceed; a watch falling behind during that send must error.
type pausedCheckpointWatch struct {
	*channelWatch
	release chan struct{}
}

func (w *pausedCheckpointWatch) Send(frame *dispatcherpb.WatchDispatchesResponse) error {
	if err := w.channelWatch.Send(frame); err != nil {
		return err
	}
	if frame.GetCaughtUp() != nil {
		select {
		case <-w.release:
		case <-w.ctx.Done():
			return w.ctx.Err()
		}
	}
	return nil
}

func TestVersionWatchReportsLegacyFloorOnResumeAndReconnectingStream(t *testing.T) {
	ctx := admitted(t)
	queueStore, databaseURL := testStoreWithURL(t, 5)
	filter := testSessionDispatchFilter("test-expired-session")
	if _, err := enqueueWithSession(t, queueStore, ctx, filter.GetSessionId(), "test-expired-environment", environmentUID, input("test-expired-command", "test-input")); err != nil {
		t.Fatal(err)
	}
	listenerURL := postgres.URLWithApplicationName(t, databaseURL, "test-dispatch-retention-reconnect")
	hub := testwakeups.NewHub(t, listenerURL.String(), store.NotifyChannel)
	watchCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	stream := &pausedCheckpointWatch{channelWatch: &channelWatch{ctx: watchCtx, frames: make(chan *dispatcherpb.WatchDispatchesResponse, 8)}, release: make(chan struct{})}
	defer close(stream.release)
	service := &Service{Store: queueStore, Hub: hub, DispatcherServices: sets.New(peertls.AppURI), WatchLease: time.Minute}
	done := make(chan error, 1)
	go func() { done <- service.WatchDispatches(&dispatcherpb.WatchDispatchesRequest{Filter: filter}, stream) }()
	watch := &versionWatch{stream: stream.channelWatch, done: done, cancel: cancel}
	watch.next(t)
	token := watch.next(t).GetResumeToken()
	generation := hub.Generation()
	var terminated bool
	if err := queueStore.DB.QueryRowContext(ctx, `SELECT pg_terminate_backend(pid) FROM pg_stat_activity
		WHERE application_name='test-dispatch-retention-reconnect' AND datname=current_database()`).Scan(&terminated); err != nil || !terminated {
		t.Fatalf("terminate watch listener: %t %v", terminated, err)
	}
	if _, err := queueStore.DB.ExecContext(ctx, "UPDATE dispatch_watch_retention SET pruned_through=999999 WHERE singleton"); err != nil {
		t.Fatal("advance legacy cursor floor:", err)
	}
	stream.release <- struct{}{}
	select {
	case err := <-done:
		if status.Code(err) != codes.OutOfRange || !strings.Contains(status.Convert(err).Message(), "resync") {
			t.Fatalf("active stream accepted cursor below legacy floor: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("active watch accepted a cursor below the legacy floor")
	}
	if len(stream.frames) != 0 {
		t.Fatal("expired stream sent a checkpoint below the legacy floor")
	}
	err := service.WatchDispatches(&dispatcherpb.WatchDispatchesRequest{Filter: filter, ResumeToken: token}, &collectedWatch{ctx: ctx})
	if status.Code(err) != codes.OutOfRange || !strings.Contains(status.Convert(err).Message(), "resync") {
		t.Fatalf("resumed stream below legacy floor: %v", err)
	}
	reconnected, cancelReconnect := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancelReconnect()
	for hub.Generation() <= generation || !hub.Connected() {
		if reconnected.Err() != nil {
			t.Fatal("watch listener did not change generation and reconnect")
		}
		runtime.Gosched()
	}
	fresh := startVersionWatch(t, ctx, queueStore, hub, filter, "")
	if frame := fresh.next(t); frame.GetDispatch() == nil || frame.GetDispatch().GetCommandId() != "test-expired-command" {
		t.Fatalf("fresh snapshot omitted current dispatch: %v", frame)
	}
	if fresh.next(t).GetCaughtUp() == nil {
		t.Fatal("fresh snapshot after explicit coverage loss missing checkpoint")
	}
	fresh.stop(t)
}

func TestVersionWatchReplicasReadHeldReceiptsFromHubWakeup(t *testing.T) {
	ctx := admitted(t)
	queueStore, databaseURL := testStoreWithURL(t, 5)
	filter := testSessionDispatchFilter("test-replicas-session")
	if _, err := enqueueWithSession(t, queueStore, ctx, filter.GetSessionId(), "test-replicas-environment", environmentUID, input("test-replicas-command", "test-input")); err != nil {
		t.Fatal(err)
	}
	var replicas []*versionWatch
	for range 2 {
		watch := startVersionWatch(t, ctx, store.NewIsolatedStoreForTest(queueStore.DB, 5), testwakeups.NewHub(t, databaseURL, store.NotifyChannel), filter, "")
		if watch.next(t).GetDispatch() == nil || watch.next(t).GetCaughtUp() == nil {
			t.Fatal("replica did not finish its snapshot")
		}
		replicas = append(replicas, watch)
	}
	// This writer is a third process's store. No replica-local fanout is involved.
	if err := store.NewIsolatedStoreForTest(queueStore.DB, 5).EndEnvironment(ctx, environmentUID); err != nil {
		t.Fatal(err)
	}
	for replica, watch := range replicas {
		row := watch.next(t).GetDispatch()
		if row.GetCommandId() != "test-replicas-command" || row.GetState() != dispatcherpb.DeliveryState_DELIVERY_STATE_QUEUED_IN_DISPATCHER || row.GetReason() != "" || row.GetEnvironmentUid() != environmentUID {
			t.Fatalf("replica %d missed deletion: %v", replica, row)
		}
		if watch.next(t).GetCaughtUp() == nil {
			t.Fatalf("replica %d did not advance deletion checkpoint", replica)
		}
		watch.stop(t)
	}
}

func TestVersionWatchIgnoresUnrelatedChangesUntilResumed(t *testing.T) {
	ctx := admitted(t)
	queueStore, databaseURL := testStoreWithURL(t, 5)
	hub := testwakeups.NewHub(t, databaseURL, store.NotifyChannel)
	filter := testSessionDispatchFilter("test-own-scope")
	// Opening the Session notifies its key, so it exists before the watch starts.
	if _, err := enqueueWithSession(t, queueStore, ctx, filter.GetSessionId(), "test-own-environment", environmentUID, input("test-own-first", "test-input")); err != nil {
		t.Fatal(err)
	}
	watch := startVersionWatch(t, ctx, queueStore, hub, filter, "")
	if watch.next(t).GetDispatch().GetCommandId() != "test-own-first" {
		t.Fatal("snapshot missed own command")
	}
	before := watch.next(t)
	if before.GetCaughtUp() == nil {
		t.Fatal("snapshot has no checkpoint")
	}
	if _, err := enqueueWithSession(t, queueStore, ctx, "test-other-scope", "test-other-environment", environmentUID, input("test-other-command", "test-input")); err != nil {
		t.Fatal(err)
	}
	if _, err := enqueueWithSession(t, queueStore, ctx, filter.GetSessionId(), "test-own-environment", environmentUID, input("test-own-command", "test-input")); err != nil {
		t.Fatal(err)
	}
	if frame := watch.next(t); frame.GetDispatch().GetCommandId() != "test-own-command" {
		t.Fatalf("unrelated change woke the Session watch: %v", frame)
	}
	if watch.next(t).GetCaughtUp() == nil {
		t.Fatal("own change has no checkpoint")
	}
	watch.stop(t)
	// A resumed stream still checkpoints past unrelated changes, which keeps quiet tokens inside retention.
	resumed := startVersionWatch(t, ctx, queueStore, hub, filter, before.GetResumeToken())
	if resumed.next(t).GetDispatch().GetCommandId() != "test-own-command" {
		t.Fatal("resume missed own change")
	}
	if after := resumed.next(t); after.GetCaughtUp() == nil || after.GetResumeToken() == before.GetResumeToken() {
		t.Fatalf("resume did not advance checkpoint: %v", after)
	}
	resumed.stop(t)
}
