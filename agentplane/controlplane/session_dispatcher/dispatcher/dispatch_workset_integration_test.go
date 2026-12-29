package dispatcher

import (
	"context"
	"strings"
	"testing"
	"time"

	dispatcherpb "github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/api/session_dispatcherpb"
	"github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/dispatcherconfig"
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

func TestDispatchWorksetTracksDeliveryAndCurrentCoverage(t *testing.T) {
	ctx := admitted(t)
	const sessionID, commandID, issueID = "workset-session", "workset-command", "workset-issue"
	queueStore, databaseURL := testStoreWithURL(t, 5)
	if _, err := enqueueWithSession(t, queueStore, ctx, sessionID, "workset-environment", environmentUID, input(commandID, "authored payload")); err != nil {
		t.Fatal(err)
	}
	if _, err := enqueueWithSession(t, queueStore, ctx, sessionID, "workset-environment", environmentUID, input(issueID, "issue payload")); err != nil {
		t.Fatal(err)
	}
	owner := claimSessionOwner(t, queueStore, sessionID)
	issueReason := "failed: " + strings.Repeat("r", 300)
	if _, err := queueStore.Settle(ctx, issueID, owner, []dispatcherpb.DeliveryState{store.QueueState}, store.FailedState, issueReason, nil); err != nil {
		t.Fatal("settle failed receipt:", err)
	}
	hub := testwakeups.NewHub(t, databaseURL, store.NotifyChannel)
	service := &Service{Store: queueStore, Hub: hub, DispatcherServices: sets.New(peertls.AppURI), WatchLease: time.Minute}
	watch := openWorksetWatch(t, ctx, service, sessionID, "")
	first := watch.next(t)
	if initial := first.GetWorkset(); len(initial.GetActive()) != 1 || initial.GetActive()[0].GetCommandId() != commandID ||
		len(initial.GetRecentIssues()) != 1 || initial.GetRecentIssues()[0].GetCommandId() != issueID ||
		!initial.GetRecentIssues()[0].GetReasonTruncated() || initial.GetRecentIssues()[0].GetReason() != issueReason[:256] {
		t.Fatalf("initial workset = %v", initial)
	}
	active, issue := first.GetWorkset().GetActive()[0], first.GetWorkset().GetRecentIssues()[0]
	if active.GetReceiptVersion() <= 0 || issue.GetReceiptVersion() <= active.GetReceiptVersion() {
		t.Fatalf("initial receipt revisions: active=%v issue=%v", active, issue)
	}
	exact := startVersionWatch(t, ctx, queueStore, hub, testSessionDispatchFilter(sessionID, issueID), "")
	if full := exact.next(t).GetDispatch(); full.GetCommandId() != issueID || full.GetReason() != issueReason {
		t.Fatalf("selected watch lost the original reason: %v", full)
	}
	exact.stop(t)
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
		admitted[0].GetReceiptVersion() <= active.GetReceiptVersion() {
		t.Fatalf("admitted workset = %v", settled.GetWorkset())
	}
	watch.stop(t)
	reconnected := openWorksetWatch(t, ctx, service, sessionID, settled.GetResumeToken())
	if replacement := reconnected.next(t).GetWorkset(); len(replacement.GetRecentAdmittedOrCancelled()) != 1 ||
		len(replacement.GetRecentIssues()) != 1 {
		t.Fatalf("resume omitted unchanged receipts: %v", replacement)
	}
	reconnected.stop(t)
	if _, err := queueStore.DB.ExecContext(ctx, "UPDATE dispatch_watch_retention SET pruned_through=999999 WHERE singleton"); err != nil {
		t.Fatal("advance legacy cursor floor:", err)
	}
	if _, _, err := queueStore.ReadDispatchWorkset(ctx, sessionID, testStoreCaller(), 0, true, 1, 1); status.Code(err) != codes.OutOfRange {
		t.Fatalf("cursor below legacy floor: %v", err)
	}
	if err := service.WatchDispatches(&dispatcherpb.WatchDispatchesRequest{WorksetSessionId: "other-session", ResumeToken: settled.GetResumeToken()}, &collectedWatch{ctx: ctx}); status.Code(err) != codes.InvalidArgument {
		t.Fatalf("cross-Session token: %v", err)
	}
	stranger := store.IdentityCaller{Identity: &identitypb.Identity{Name: "unrelated", Uid: environmentUID}}
	hidden, _, err := queueStore.ReadDispatchWorkset(ctx, sessionID, stranger, 0, false, 1, 1)
	if err != nil || len(hidden.GetRecentAdmittedOrCancelled()) != 0 {
		t.Fatalf("another Identity saw the workset: %v, %v", hidden, err)
	}
}

func TestDispatchWorksetRPCReportsEachBound(t *testing.T) {
	const sessionID = "workset-rpc-session"
	queueStore, databaseURL := testStoreWithURL(t, 2048)
	if _, err := enqueueWithSession(t, queueStore, t.Context(), sessionID, "workset-rpc-environment", environmentUID, input("head", "large payload omitted")); err != nil {
		t.Fatal(err)
	}
	if _, err := queueStore.DB.ExecContext(t.Context(), `INSERT INTO dispatch_record
		(command_id,session_id,environment_name,environment_uid,operation_value,command,state_value,reason,created_at,updated_at)
		SELECT 'workset-' || rows.i,session_id,environment_name,environment_uid,operation_value,command,
			CASE WHEN rows.i <= 1024 THEN $1::integer
				WHEN rows.i <= 1045 THEN $2::integer ELSE $3::integer END,
			repeat('r',300),now(),now()
		FROM dispatch_record CROSS JOIN generate_series(1,1066) AS rows(i) WHERE command_id='head'`, store.QueueState, store.FailedState, store.CancelledState); err != nil {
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
	for _, tc := range []struct {
		active, recent         int32
		accept                 bool
		wantActive, wantRecent int
	}{
		{3, 2, true, 3, 2},
		{1025, 21, true, 1025, 21},
		{1025, 21, false, 1024, 20},
	} {
		other := appDispatcherClient(t, &Service{
			Store: queueStore, Hub: hub, WatchLease: time.Minute, DispatcherServices: sets.New(peertls.AppURI),
			DispatchLimits: &dispatcherconfig.DispatchLimits{Active: &tc.active, RecentPerCategory: &tc.recent},
		})
		reopened, err := other.WatchDispatches(ctx, &dispatcherpb.WatchDispatchesRequest{
			WorksetSessionId: sessionID, ResumeToken: frame.GetResumeToken(), AcceptDispatchLimits: tc.accept,
		})
		if err != nil {
			t.Fatal(err)
		}
		next, err := reopened.Recv()
		if err != nil {
			t.Fatal(err)
		}
		got := next.GetWorkset()
		if len(got.GetActive()) != tc.wantActive || len(got.GetRecentIssues()) != tc.wantRecent ||
			len(got.GetRecentAdmittedOrCancelled()) != tc.wantRecent ||
			int(got.GetActiveLimit()) != tc.wantActive || int(got.GetRecentPerCategoryLimit()) != tc.wantRecent ||
			got.GetMoreActiveAvailable() != (tc.wantActive < 1025) || got.GetMoreRecentIssuesAvailable() != (tc.wantRecent < 21) ||
			got.GetMoreRecentAdmittedOrCancelledAvailable() != (tc.wantRecent < 21) {
			t.Fatalf("replacement for %+v: active %d, recent %d/%d", tc, len(got.GetActive()), len(got.GetRecentIssues()), len(got.GetRecentAdmittedOrCancelled()))
		}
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

func TestDispatchFilterLimitOnReconnect(t *testing.T) {
	queue, url := testStoreWithURL(t, 5)
	hub := testwakeups.NewHub(t, url, store.NotifyChannel)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	client := func(limit int32) dispatcherpb.SessionDispatcherServiceClient {
		return appDispatcherClient(t, &Service{
			Store: queue, Hub: hub, WatchLease: time.Minute, DispatcherServices: sets.New(peertls.AppURI),
			DispatchLimits: &dispatcherconfig.DispatchLimits{FilterCommands: &limit},
		})
	}
	filter := &dispatcherpb.DispatchFilter{Scope: &dispatcherpb.DispatchFilter_SessionId{SessionId: "test-session"}, CommandIds: []string{"a", "b"}}
	request := &dispatcherpb.WatchDispatchesRequest{Filter: filter, AcceptDispatchLimits: true}
	first := func(c dispatcherpb.SessionDispatcherServiceClient) (*dispatcherpb.WatchDispatchesResponse, error) {
		stream, err := c.WatchDispatches(ctx, request)
		if err != nil {
			return nil, err
		}
		return stream.Recv()
	}
	opening, err := first(client(2))
	if err != nil || opening.GetCaughtUp() == nil {
		t.Fatalf("opening: %v %v", opening, err)
	}
	request.ResumeToken = opening.GetResumeToken()
	smaller := client(1)
	hint, err := first(smaller)
	if err != nil || hint.GetFilterLimit() != 1 || hint.GetResumeToken() != "" {
		t.Fatalf("hint: %v %v", hint, err)
	}
	request.AcceptDispatchLimits = false
	if _, err := first(smaller); status.Code(err) != codes.InvalidArgument {
		t.Fatalf("legacy watch: %v", err)
	}
	if _, err := smaller.ListDispatches(ctx, &dispatcherpb.ListDispatchesRequest{Filter: filter}); status.Code(err) != codes.InvalidArgument {
		t.Fatalf("list: %v", err)
	}
}
