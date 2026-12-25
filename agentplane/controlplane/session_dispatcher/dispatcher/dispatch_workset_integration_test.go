package dispatcher

import (
	"context"
	"strings"
	"testing"
	"time"

	dispatcherpb "github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/dispatcher/api/session/session_dispatcherpb"
	"github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/internal/store"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	eventlogpb "github.com/agentydragon/ducktape/agentplane/proto/event_log"
	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"
	testwakeups "github.com/agentydragon/ducktape/agentplane/testing/wakeups"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"k8s.io/apimachinery/pkg/util/sets"
)

func openWorksetWatch(t *testing.T, ctx context.Context, service *Service, sessionID, token string) *versionWatch {
	t.Helper()
	ctx, cancel := context.WithCancel(ctx)
	watch := &versionWatch{stream: &channelWatch{ctx: ctx, frames: make(chan *dispatcherpb.WatchDispatchesResponse, 8)}, done: make(chan error, 1), cancel: cancel}
	go func() {
		watch.done <- service.WatchDispatches(&dispatcherpb.WatchDispatchesRequest{WorksetSessionId: sessionID, ResumeToken: token}, watch.stream)
	}()
	t.Cleanup(cancel)
	return watch
}

func TestDispatchWorksetTracksDeliveryAndLegacyCoverage(t *testing.T) {
	ctx := admitted(t)
	const sessionID, commandID = "workset-session", "workset-command"
	queueStore, databaseURL := testStoreWithURL(t, 5)
	if _, err := enqueueWithSession(t, queueStore, ctx, sessionID, "workset-sandbox", sandboxUID, input(commandID, "authored payload")); err != nil {
		t.Fatal(err)
	}
	// A pre-retention Dispatcher left a deletion receipt for this Session. It
	// contributes current metadata but no command payload.
	legacyReason := "sandbox_deleted: " + strings.Repeat("r", 300)
	if _, err := queueStore.DB.ExecContext(ctx, `INSERT INTO dispatch_tombstone
		(command_id,version,session_id,operation_value,state_value,reason,wake_assessment,created_at,updated_at)
		SELECT 'legacy',nextval('dispatch_version_seq'),session_id,operation_value,$3,$2,
			wake_assessment,created_at,updated_at FROM dispatch WHERE command_id=$1`, commandID, legacyReason, store.UnknownState); err != nil {
		t.Fatal(err)
	}
	hub := testwakeups.NewHub(t, databaseURL, store.NotifyChannel)
	service := &Service{Store: queueStore, Hub: hub, DispatcherServices: sets.New(peertls.AppURI), WatchLease: time.Minute}
	watch := openWorksetWatch(t, ctx, service, sessionID, "")
	first := watch.next(t)
	if initial := first.GetWorkset(); len(initial.GetActive()) != 1 || initial.GetActive()[0].GetCommandId() != commandID ||
		len(initial.GetRecentIssues()) != 1 || initial.GetRecentIssues()[0].GetCommandId() != "legacy" ||
		!initial.GetRecentIssues()[0].GetReasonTruncated() || initial.GetRecentIssues()[0].GetReason() != legacyReason[:256] {
		t.Fatalf("initial workset = %v", initial)
	}
	active, legacy := first.GetWorkset().GetActive()[0], first.GetWorkset().GetRecentIssues()[0]
	if active.GetLegacyDeletionReceipt() || !legacy.GetLegacyDeletionReceipt() ||
		active.GetReceiptVersion() <= 0 || legacy.GetReceiptVersion() <= active.GetReceiptVersion() {
		t.Fatalf("initial receipt revisions: live=%v legacy=%v", active, legacy)
	}
	exact := startVersionWatch(t, ctx, queueStore, hub, testSessionDispatchFilter(sessionID, "legacy"), "")
	if full := exact.next(t).GetDispatch(); full.GetCommandId() != "legacy" || full.GetReason() != legacyReason {
		t.Fatalf("selected watch lost the original legacy reason: %v", full)
	}
	exact.stop(t)
	owner := claimSessionOwner(t, queueStore, sessionID)
	if _, err := queueStore.Settle(ctx, commandID, owner, []dispatcherpb.DeliveryState{store.QueueState}, store.DeliveringState, "", nil); err != nil {
		t.Fatal(err)
	}
	if delivering := watch.next(t).GetWorkset(); len(delivering.GetActive()) != 1 ||
		delivering.GetActive()[0].GetState() != dispatcherpb.DeliveryState_DELIVERY_STATE_DELIVERING_TO_RUNNER ||
		delivering.GetActive()[0].GetReceiptVersion() <= active.GetReceiptVersion() {
		t.Fatalf("delivering workset = %v", delivering)
	}
	if _, err := queueStore.Settle(ctx, commandID, owner, []dispatcherpb.DeliveryState{store.DeliveringState}, store.AdmittedState, "", &eventlogpb.EventEntry{Cursor: 1}); err != nil {
		t.Fatal(err)
	}
	settled := watch.next(t)
	admitted := settled.GetWorkset().GetRecentAdmittedOrCancelled()
	if len(settled.GetWorkset().GetActive()) != 0 || len(admitted) != 1 ||
		admitted[0].GetCommandId() != commandID || !admitted[0].GetJournalAdmitted() ||
		admitted[0].GetReceiptVersion() <= active.GetReceiptVersion() || admitted[0].GetLegacyDeletionReceipt() {
		t.Fatalf("admitted workset = %v", settled.GetWorkset())
	}
	watch.stop(t)
	reconnected := openWorksetWatch(t, ctx, service, sessionID, settled.GetResumeToken())
	if replacement := reconnected.next(t).GetWorkset(); len(replacement.GetRecentAdmittedOrCancelled()) != 1 ||
		len(replacement.GetRecentIssues()) != 1 {
		t.Fatalf("resume omitted unchanged receipts: %v", replacement)
	}
	// Pruning a shown receipt wakes its current Session watch. An older
	// checkpoint below the coverage floor receives an explicit error.
	if _, err := queueStore.DB.ExecContext(ctx, "UPDATE dispatch_tombstone SET deleted_at=clock_timestamp()-interval '48 hours'"); err != nil {
		t.Fatal(err)
	}
	if count, err := queueStore.PruneDispatchTombstones(ctx); err != nil || count != 1 {
		t.Fatalf("prune: %d, %v", count, err)
	}
	if replacement := reconnected.next(t).GetWorkset(); len(replacement.GetRecentIssues()) != 0 {
		t.Fatalf("pruned receipt still visible: %v", replacement)
	}
	reconnected.stop(t)
	_, _, err := queueStore.ReadDispatchWorkset(ctx, sessionID, testStoreCaller(), 0, true)
	if status.Code(err) != codes.OutOfRange {
		t.Fatalf("expired checkpoint: %v", err)
	}
	if err := service.WatchDispatches(&dispatcherpb.WatchDispatchesRequest{WorksetSessionId: "other-session", ResumeToken: settled.GetResumeToken()}, &collectedWatch{ctx: ctx}); status.Code(err) != codes.InvalidArgument {
		t.Fatalf("cross-Session token: %v", err)
	}
	stranger := store.IdentityCaller{Identity: &identitypb.Identity{Name: "unrelated", Uid: sandboxUID}}
	hidden, _, err := queueStore.ReadDispatchWorkset(ctx, sessionID, stranger, 0, false)
	if err != nil || len(hidden.GetRecentAdmittedOrCancelled()) != 0 {
		t.Fatalf("another Identity saw the workset: %v, %v", hidden, err)
	}
}

func TestDispatchWorksetRPCReportsEachBound(t *testing.T) {
	const sessionID = "workset-rpc-session"
	queueStore, databaseURL := testStoreWithURL(t, 2048)
	if _, err := enqueueWithSession(t, queueStore, t.Context(), sessionID, "workset-rpc-sandbox", sandboxUID, input("head", "large payload omitted")); err != nil {
		t.Fatal(err)
	}
	if _, err := queueStore.DB.ExecContext(t.Context(), `INSERT INTO dispatch
		(command_id,session_id,sandbox_name,sandbox_uid,operation_value,command,state_value,reason,created_at,updated_at)
		SELECT 'workset-' || rows.i,session_id,sandbox_name,sandbox_uid,operation_value,command,
			CASE WHEN rows.i <= 1024 THEN $1::integer
				WHEN rows.i <= 1045 THEN $2::integer ELSE $3::integer END,
			repeat('r',300),now(),now()
		FROM dispatch CROSS JOIN generate_series(1,1066) AS rows(i) WHERE command_id='head'`, store.QueueState, store.FailedState, store.CancelledState); err != nil {
		t.Fatal(err)
	}
	hub := testwakeups.NewHub(t, databaseURL, store.NotifyChannel)
	service := &Service{Store: queueStore, Hub: hub, WatchLease: time.Minute, DispatcherServices: sets.New(peertls.AppURI)}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	client := appDispatcherClient(t, service)
	stream, err := client.WatchDispatches(ctx, &dispatcherpb.WatchDispatchesRequest{WorksetSessionId: sessionID})
	if err != nil {
		t.Fatal(err)
	}
	frame, err := stream.Recv()
	if err != nil {
		t.Fatal(err)
	}
	wire, err := proto.Marshal(frame)
	if err != nil {
		t.Fatal(err)
	}
	result := frame.GetWorkset()
	if frame.GetResumeToken() == "" || result.GetSessionId() != sessionID || len(result.GetActive()) != 1024 ||
		!result.GetMoreActiveAvailable() || len(result.GetRecentIssues()) != 20 || !result.GetMoreRecentIssuesAvailable() ||
		len(result.GetRecentAdmittedOrCancelled()) != 20 || !result.GetMoreRecentAdmittedOrCancelledAvailable() {
		t.Fatalf("unexpected workset bounds: active=%d/%t issues=%d/%t admitted=%d/%t",
			len(result.GetActive()), result.GetMoreActiveAvailable(),
			len(result.GetRecentIssues()), result.GetMoreRecentIssuesAvailable(),
			len(result.GetRecentAdmittedOrCancelled()), result.GetMoreRecentAdmittedOrCancelledAvailable())
	}
	if first := result.GetActive()[0].GetCommandId(); first != "head" {
		t.Fatalf("queue order lost: first = %q", first)
	}
	if issue := result.GetRecentIssues()[0]; !issue.GetReasonTruncated() || len(issue.GetReason()) != 256 ||
		result.GetActive()[0].GetReasonTruncated() || strings.Contains(string(wire), "large payload omitted") {
		t.Fatal("workset delivered unbounded reason or authored payload")
	}
	for _, request := range []*dispatcherpb.WatchDispatchesRequest{
		{},
		{WorksetSessionId: sessionID, Filter: &dispatcherpb.DispatchFilter{Scope: &dispatcherpb.DispatchFilter_SessionId{SessionId: sessionID}}},
	} {
		rejected, err := client.WatchDispatches(ctx, request)
		if err == nil {
			_, err = rejected.Recv()
		}
		if status.Code(err) != codes.InvalidArgument {
			t.Fatalf("invalid filter %v: got %v, want InvalidArgument", request, err)
		}
	}
}
