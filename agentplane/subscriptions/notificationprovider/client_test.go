package notificationprovider

import (
	"context"
	"errors"
	"io"
	"testing"
	"testing/synctest"
	"time"

	"github.com/agentydragon/ducktape/agentplane/testing/metrics"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	"google.golang.org/protobuf/types/known/emptypb"
	"google.golang.org/protobuf/types/known/timestamppb"

	pb "github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/api/session_dispatcherpb"
	"google.golang.org/grpc"
)

type receiptDispatcher struct {
	pb.SessionDispatcherServiceClient
	deliveries []*pb.ProviderDelivery
}

func (d receiptDispatcher) DeliverProviderObservation(context.Context, *pb.DeliverProviderObservationRequest, ...grpc.CallOption) (*pb.DeliverProviderObservationResponse, error) {
	return &pb.DeliverProviderObservationResponse{Deliveries: d.deliveries}, nil
}

func TestBatchReceipts(t *testing.T) {
	request := &pb.DeliverProviderObservationRequest{
		Provider: "github", SourceEventKey: "comment:17", SubscriptionIds: []string{"a", "b"},
	}
	a := &pb.ProviderDelivery{SubscriptionId: "a", Outcome: pb.ProviderDelivery_OUTCOME_DELIVERED, Cursor: 42}
	b := &pb.ProviderDelivery{SubscriptionId: "b", Outcome: pb.ProviderDelivery_OUTCOME_PENDING}
	client := Client{Dispatcher: receiptDispatcher{deliveries: []*pb.ProviderDelivery{a, b}}}
	got, err := client.Deliver(t.Context(), request)
	if err != nil || len(got) != 2 || !Settled(got[0]) || got[0].Cursor != 42 || Settled(got[1]) {
		t.Fatalf("mixed outcomes: %v, %v", got, err)
	}

	for _, malformed := range [][]*pb.ProviderDelivery{
		{a},
		{b, a},
		{a, a},
		{a, nil},
		{a, b, b},
		{{SubscriptionId: "a", Outcome: pb.ProviderDelivery_OUTCOME_DELIVERED}, b},
		{a, {SubscriptionId: "b", Outcome: pb.ProviderDelivery_OUTCOME_DELIVERED, Cursor: -1}},
		{a, {SubscriptionId: "b", Outcome: pb.ProviderDelivery_OUTCOME_EXPIRED, Cursor: 42}},
	} {
		client.Dispatcher = receiptDispatcher{deliveries: malformed}
		if got, err := client.Deliver(t.Context(), request); err == nil || got != nil {
			t.Errorf("unsafe receipt %v returned %v, %v", malformed, got, err)
		}
	}
}

func TestPendingSnapshot(t *testing.T) {
	reader := metrics.Global(t)
	m, err := newWatchMetrics("actions")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	active := map[string]*pb.ProviderSubscription{
		"accepted": {Accepted: true, CreatedAt: timestamppb.New(now.Add(-time.Hour)), ExpiresAt: timestamppb.New(now.Add(time.Hour))},
		"expired":  {CreatedAt: timestamppb.New(now.Add(-time.Hour)), ExpiresAt: timestamppb.New(now)},
		"new":      {CreatedAt: timestamppb.New(now), ExpiresAt: timestamppb.New(now.Add(time.Hour))},
		"waiting":  {CreatedAt: timestamppb.New(now.Add(-time.Minute)), ExpiresAt: timestamppb.New(now.Add(time.Hour))},
	}
	check := func(count int64, age float64) {
		t.Helper()
		m.sample(t.Context(), active, now)
		data := metrics.Collect(t, reader)
		pending := data[watchPrefix+"pending"].Data.(metricdata.Gauge[int64]).DataPoints[0]
		oldest := data[watchPrefix+"oldest_pending_seconds"].Data.(metricdata.Gauge[float64]).DataPoints[0]
		if pending.Value != count || oldest.Value != age || pending.Attributes.Len() != 1 || pending.Attributes.ToSlice()[0].Value.AsString() != "actions" {
			t.Fatalf("unexpected snapshot: %v", data)
		}
	}
	check(2, 60)
	active["waiting"].Accepted = true
	delete(active, "new")
	check(0, 0)
}

type watchDispatcher struct {
	pb.SessionDispatcherServiceClient
	streams chan chan *pb.WatchProviderSubscriptionsResponse
}

type watchStream struct {
	grpc.ClientStream
	ctx    context.Context
	frames chan *pb.WatchProviderSubscriptionsResponse
}

func (s watchStream) Recv() (*pb.WatchProviderSubscriptionsResponse, error) {
	select {
	case <-s.ctx.Done():
		return nil, s.ctx.Err()
	case f, ok := <-s.frames:
		if !ok {
			return nil, io.EOF
		}
		return f, nil
	}
}

func (d watchDispatcher) WatchProviderSubscriptions(ctx context.Context, _ *pb.WatchProviderSubscriptionsRequest, _ ...grpc.CallOption) (grpc.ServerStreamingClient[pb.WatchProviderSubscriptionsResponse], error) {
	frames := make(chan *pb.WatchProviderSubscriptionsResponse, 16)
	d.streams <- frames
	return watchStream{ctx: ctx, frames: frames}, nil
}

func upsert(id string) *pb.WatchProviderSubscriptionsResponse {
	return &pb.WatchProviderSubscriptionsResponse{Change: &pb.WatchProviderSubscriptionsResponse_Upsert{Upsert: &pb.ProviderSubscription{SubscriptionId: id, Accepted: true, ExpiresAt: timestamppb.New(time.Now().Add(time.Hour))}}}
}

func TestProviderWatchDistinguishesRenewalFromEOF(t *testing.T) {
	for _, tc := range []struct {
		name    string
		planned bool
		want    error
	}{
		{"old Dispatcher clean EOF", false, io.EOF},
		{"explicit renewal", true, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithTimeout(t.Context(), time.Second)
				defer cancel()
				m, err := newWatchMetrics("github")
				if err != nil {
					t.Fatal(err)
				}
				d := watchDispatcher{streams: make(chan chan *pb.WatchProviderSubscriptionsResponse, 1)}
				go func() {
					frames := <-d.streams
					frames <- &pb.WatchProviderSubscriptionsResponse{Change: &pb.WatchProviderSubscriptionsResponse_CaughtUp{CaughtUp: &pb.CaughtUp{}}}
					if tc.planned {
						frames <- &pb.WatchProviderSubscriptionsResponse{Change: &pb.WatchProviderSubscriptionsResponse_ReconnectRequired{ReconnectRequired: &emptypb.Empty{}}}
					} else {
						close(frames)
					}
				}()
				caughtUp, err := (Client{Dispatcher: d}).watch(ctx, "github", time.Second, func(context.Context, string, *pb.ProviderSubscription) (Follow, error) {
					t.Error("no assignments were sent")
					return nil, nil
				}, m)
				if !caughtUp || !errors.Is(err, tc.want) {
					t.Fatalf("watch returned caughtUp=%t, err=%v; want caughtUp=true, err=%v", caughtUp, err, tc.want)
				}
			})
		})
	}
}

func TestSlowAssignmentDoesNotBlockWatch(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, stop := context.WithCancel(t.Context())
		defer stop()
		d := watchDispatcher{streams: make(chan chan *pb.WatchProviderSubscriptionsResponse, 1)}
		started := make(chan *pb.ProviderSubscription, 16)
		ended := make(chan string, 16)
		release := make(chan struct{})
		prepare := func(ctx context.Context, _ string, w *pb.ProviderSubscription) (Follow, error) {
			started <- w
			if w.SubscriptionId == "slow" {
				select {
				case <-release:
				case <-ctx.Done():
				}
			}
			ended <- w.SubscriptionId
			return nil, ctx.Err()
		}
		go (Client{Dispatcher: d}).Run(ctx, "github", time.Minute, prepare)
		stream := <-d.streams
		stream <- upsert("slow")
		synctest.Wait()
		if len(started) != 1 {
			t.Fatal("slow assignment never started")
		}
		<-started
		stream <- upsert("slow")
		latest := upsert("slow")
		stream <- latest
		stream <- upsert("fast")
		stream <- &pb.WatchProviderSubscriptionsResponse{Change: &pb.WatchProviderSubscriptionsResponse_CaughtUp{CaughtUp: &pb.CaughtUp{}}}
		synctest.Wait()
		if len(started) != 1 || len(ended) != 1 || <-ended != "fast" {
			t.Fatal("blocked unrelated assignment or overlapped calls for slow")
		}
		<-started
		release <- struct{}{}
		synctest.Wait()
		if len(started) != 1 || <-started != latest.GetUpsert() {
			t.Fatal("expected only latest upsert after slow call")
		}
		stream <- &pb.WatchProviderSubscriptionsResponse{Change: &pb.WatchProviderSubscriptionsResponse_RemovedId{RemovedId: "slow"}}
		synctest.Wait()
		if len(ended) != 2 {
			t.Fatal("removal did not cancel in-flight work")
		}
		close(stream)
		synctest.Wait()
		time.Sleep(time.Second)
		synctest.Wait()
		if len(d.streams) != 1 {
			t.Fatal("failed to reconnect")
		}
		next := <-d.streams
		next <- upsert("new")
		synctest.Wait()
		time.Sleep(10 * time.Second)
		synctest.Wait()
		if len(started) != 2 || (<-started).SubscriptionId != "new" || (<-started).SubscriptionId != "new" {
			t.Fatal("refresh reused stale snapshot")
		}
	})
}

func TestReadinessClearsBeforeWorkerDrain(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		reader := metrics.Global(t)
		ctx, stop := context.WithCancel(t.Context())
		defer stop()
		d := watchDispatcher{streams: make(chan chan *pb.WatchProviderSubscriptionsResponse, 1)}
		started := make(chan struct{})
		release := make(chan struct{})
		defer close(release)
		prepare := func(ctx context.Context, _ string, _ *pb.ProviderSubscription) (Follow, error) {
			close(started)
			<-release
			return nil, ctx.Err()
		}
		go (Client{Dispatcher: d}).Run(ctx, "github", time.Minute, prepare)
		stream := <-d.streams
		check := func(want int64) {
			t.Helper()
			synctest.Wait()
			data := metrics.Collect(t, reader)
			if got := data[watchPrefix+"watch_ready"].Data.(metricdata.Gauge[int64]).DataPoints[0].Value; got != want {
				t.Fatalf("watch readiness = %d, want %d", got, want)
			}
		}
		stream <- upsert("blocked")
		<-started
		check(0)
		stream <- &pb.WatchProviderSubscriptionsResponse{Change: &pb.WatchProviderSubscriptionsResponse_CaughtUp{CaughtUp: &pb.CaughtUp{}}}
		check(1)
		close(stream)
		check(0)
	})
}

func TestRetryUntilRecoveryOrExpiry(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, stop := context.WithCancel(t.Context())
		defer stop()
		d := watchDispatcher{streams: make(chan chan *pb.WatchProviderSubscriptionsResponse, 1)}
		restore := time.Now().Add(3 * time.Minute)
		attempts := make(chan string, 64)
		delivered := make(chan string, 64)
		prepare := func(_ context.Context, _ string, w *pb.ProviderSubscription) (Follow, error) {
			return func(context.Context) error {
				attempts <- w.SubscriptionId
				if time.Now().Before(restore) {
					return io.ErrUnexpectedEOF
				}
				delivered <- w.SubscriptionId
				return nil
			}, nil
		}
		go (Client{Dispatcher: d}).Run(ctx, "actions", time.Minute, prepare)
		stream := <-d.streams
		short := upsert("short")
		short.GetUpsert().ExpiresAt = timestamppb.New(time.Now().Add(time.Minute))
		stream <- short
		stream <- upsert("long")
		synctest.Wait()
		time.Sleep(3*time.Minute + time.Second)
		synctest.Wait()
		counts := map[string]int{}
		for len(attempts) > 0 {
			counts[<-attempts]++
		}
		if counts["short"] < 2 || counts["long"] <= counts["short"] || len(delivered) != 1 || <-delivered != "long" {
			t.Fatalf("unexpected retry or delivery after outage: attempts=%v, remaining deliveries=%d", counts, len(delivered))
		}
	})
}
