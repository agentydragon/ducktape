package controller

import (
	"context"
	"io"
	"testing"
	"testing/synctest"
	"time"

	"github.com/agentydragon/ducktape/agentplane/policy/api/policypb"
	"google.golang.org/grpc"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/util/workqueue"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"
)

type credentialWatchClient struct {
	policypb.PolicyServiceClient
	calls chan *credentialStream
}

type credentialStream struct {
	grpc.ClientStream
	ctx    context.Context
	owner  *policypb.WorkloadRegistrationOwner
	frames chan bool
}

func (c *credentialWatchClient) WatchEnvironmentWorkloadIdentity(ctx context.Context, req *policypb.WatchEnvironmentWorkloadIdentityRequest, _ ...grpc.CallOption) (grpc.ServerStreamingClient[policypb.WatchEnvironmentWorkloadIdentityResponse], error) {
	stream := &credentialStream{ctx: ctx, owner: req.GetOwner(), frames: make(chan bool)}
	c.calls <- stream
	return stream, nil
}

func (s *credentialStream) Recv() (*policypb.WatchEnvironmentWorkloadIdentityResponse, error) {
	select {
	case <-s.ctx.Done():
		return nil, s.ctx.Err()
	case ready, ok := <-s.frames:
		if !ok {
			return nil, io.EOF
		}
		return &policypb.WatchEnvironmentWorkloadIdentityResponse{CredentialReady: ready}, nil
	}
}

func TestCredentialChanges(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		client := &credentialWatchClient{calls: make(chan *credentialStream, 4)}
		r := &Reconciler{RegistrationWatch: client}
		q := workqueue.NewTypedRateLimitingQueue(workqueue.DefaultTypedControllerRateLimiter[reconcile.Request]())
		defer q.ShutDown()
		if err := r.credentialChanges().Start(ctx, q); err != nil {
			t.Fatal(err)
		}
		owner := credentialOwner{key: types.NamespacedName{Namespace: "test", Name: "environment"}, uid: "first"}
		r.watchPending(owner, time.Minute)
		r.watchPending(owner, time.Minute)
		first := <-client.calls
		first.frames <- false
		synctest.Wait()
		if len(client.calls) != 0 || q.Len() != 0 || first.owner.GetNamespace() != "test" || first.owner.GetName() != "environment" || first.owner.GetEnvironmentUid() != "first" {
			t.Fatalf("unexpected pending watch %v, extra calls %d, queued %d", first.owner, len(client.calls), q.Len())
		}
		// Reuse of a name must not suppress the new owner's watch.
		owner.uid = "second"
		r.watchPending(owner, time.Minute)
		second := <-client.calls
		close(first.frames)
		synctest.Wait()
		if first.ctx.Err() == nil || q.Len() != 0 {
			t.Fatalf("interrupted watch %v, queued %d", first.ctx.Err(), q.Len())
		}
		second.frames <- true
		synctest.Wait()
		if second.owner.GetEnvironmentUid() != "second" || second.ctx.Err() == nil || q.Len() != 1 {
			t.Fatalf("ready watch %v, context %v, queued %d", second.owner, second.ctx.Err(), q.Len())
		}
		item, _ := q.Get()
		q.Done(item)
		if item.NamespacedName != owner.key {
			t.Fatalf("queued %v", item)
		}
		// An older peer can send only the subject. Leave recovery to the scheduled retry.
		r.watchPending(owner, time.Minute)
		old := <-client.calls
		old.frames <- false
		time.Sleep(time.Minute)
		synctest.Wait()
		if old.ctx.Err() != context.DeadlineExceeded || q.Len() != 0 {
			t.Fatalf("expired watch %v, queued %d", old.ctx.Err(), q.Len())
		}
		r.watchPending(owner, time.Minute)
		last := <-client.calls
		cancel()
		synctest.Wait()
		if last.ctx.Err() != context.Canceled || q.Len() != 0 {
			t.Fatalf("stopped watch %v, queued %d", last.ctx.Err(), q.Len())
		}
	})
}
