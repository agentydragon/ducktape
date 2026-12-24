package service

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/hostresources"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/sandboxclaims"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/runtimeconfig"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/sandboxapi"
	environmentpb "github.com/agentydragon/ducktape/agentplane/controlplane/environments/v1"
	environmentruntimepb "github.com/agentydragon/ducktape/agentplane/env/runtime/control/environmentruntimepb"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"
	"k8s.io/apimachinery/pkg/types"
)

type resourceReaderStub struct {
	batches [][]hostresources.Target
}

func (r *resourceReaderStub) ReadBatch(_ context.Context, targets []hostresources.Target) ([]hostresources.Result, error) {
	r.batches = append(r.batches, slices.Clone(targets))
	results := make([]hostresources.Result, len(targets))
	for i, target := range targets {
		results[i] = hostresources.Result{
			EnvironmentUID:  target.EnvironmentUID,
			WorkloadRunning: true,
			Readings: []*environmentpb.ResourceReading{{
				Id: "container/launcher", Label: "launcher",
				Resource: &environmentpb.ResourceReading_ContainerMemory{ContainerMemory: &environmentpb.ContainerMemory{Container: "launcher"}},
			}},
		}
	}
	return results, nil
}

type guestResourceStub struct{}

func (guestResourceStub) ResourceSample(*identitypb.EnvironmentTarget, string) (*environmentruntimepb.RuntimeResources, string) {
	available := int64(4 << 20)
	return &environmentruntimepb.RuntimeResources{
		SampledAt: timestamppb.New(time.Now()), MemoryTotalBytes: protoInt64(100 << 20), MemoryAvailableBytes: &available,
	}, "current-boot"
}

func TestDetailedAndBatchResourcesPreserveIndependentGuestSamples(t *testing.T) {
	sandbox := sandboxObject(types.UID(sandboxUID))
	sandbox.Status.Incarnation = &sandboxapi.Incarnation{Name: "worker", UID: "current-pod"}
	sandbox.Status.RunnerCredential = &sandboxapi.RunnerCredential{Kind: sandboxapi.RunnerCredentialKindVM, PodUID: "current-pod"}
	objects := readerWithObjects(t, sandbox, executionAccountObject(types.UID(sandboxUID)))
	policy := newPolicy(t)
	host := &resourceReaderStub{}
	service, err := New(discoveryNamespace, objects.objects, policy.View(), runtimeconfig.Catalog{}, discoveryLifecycle(t, policy, objects, nil), objects.options(Options{
		Claims: sandboxclaims.Disabled(), HostResources: host, GuestResources: guestResourceStub{},
	}))
	if err != nil {
		t.Fatal(err)
	}
	rpc := environmentpb.NewEnvironmentServiceClient(serveFixture(t, fixtureMethods(t), func(server *grpc.Server) {
		environmentpb.RegisterEnvironmentServiceServer(server, service)
	}))
	ctx := serviceContext(t, peertls.AppURI)
	detailStream, err := rpc.WatchEnvironmentResources(ctx, &environmentpb.GetEnvironmentResourcesRequest{EnvironmentUid: sandboxUID})
	if err != nil {
		t.Fatal(err)
	}
	details, err := detailStream.Recv()
	if err != nil {
		t.Fatal(err)
	}
	if details.Status != environmentpb.ResourceStatus_RESOURCE_STATUS_AVAILABLE || len(details.Readings) != 2 ||
		details.Readings[0].SampledAt != nil || details.Readings[0].Warning != nil ||
		details.Readings[1].GetGuestMemory() == nil || details.Readings[1].Warning == nil {
		t.Fatalf("detailed resources lost the partial host or fresh guest reading: %+v", details)
	}
	if got := host.batches[0]; len(got) != 1 || got[0].Incarnation == nil || got[0].Incarnation.UID != "current-pod" {
		t.Fatalf("host provider target = %+v", got)
	}

	batchStream, err := rpc.WatchEnvironmentResourceSummaries(ctx, &environmentpb.BatchGetEnvironmentResourceSummariesRequest{
		EnvironmentUids: []string{sandboxUID, sandboxUID},
	})
	if err != nil {
		t.Fatal(err)
	}
	batch, err := batchStream.Recv()
	if err != nil {
		t.Fatal(err)
	}
	if len(host.batches) != 2 || len(host.batches[1]) != 2 {
		t.Fatalf("batch request did not reach the host provider in one call: %v", host.batches)
	}
	for _, summary := range batch.Items {
		if summary.Status != details.Status || !slices.Equal(summary.SampledResourceIds, []string{"guest/memory"}) ||
			len(summary.Warnings) != 1 || summary.Warnings[0].Reason != details.Readings[1].Warning.Reason {
			t.Errorf("batch summary diverged from detailed readings: %+v", summary)
		}
	}
	invalid, err := rpc.WatchEnvironmentResourceSummaries(ctx, &environmentpb.BatchGetEnvironmentResourceSummariesRequest{EnvironmentUids: []string{"invalid"}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := invalid.Recv(); status.Code(err) != codes.InvalidArgument {
		t.Errorf("invalid UID batch error = %v, want InvalidArgument", err)
	}
}

func protoInt64(value int64) *int64 { return &value }

var (
	_ hostresources.Reader = (*resourceReaderStub)(nil)
	_ GuestResources       = guestResourceStub{}
)
