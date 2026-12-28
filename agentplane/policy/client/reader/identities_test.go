package reader

import (
	"context"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/policy/api/policypb"
	resourcepb "github.com/agentydragon/ducktape/agentplane/policy/api/resourcev1"
	"github.com/agentydragon/ducktape/agentplane/policy/client/identitycache"
	"github.com/agentydragon/ducktape/agentplane/testing/grpcserver"
	"github.com/agentydragon/ducktape/agentplane/testing/kubeapiserver"
	"github.com/agentydragon/ducktape/agentplane/watchhealth"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/emptypb"
)

// fakeIdentities serves each WatchIdentities call from the next session a test opens; closing a
// session ends its stream.
type fakeIdentities struct {
	policypb.UnimplementedPolicyServiceServer
	sessions chan chan *policypb.WatchIdentitiesResponse
}

func (f *fakeIdentities) WatchIdentities(_ *policypb.WatchIdentitiesRequest, stream grpc.ServerStreamingServer[policypb.WatchIdentitiesResponse]) error {
	select {
	case session := <-f.sessions:
		for frame := range session {
			if err := stream.Send(frame); err != nil {
				return err
			}
		}
		return status.Error(codes.Unavailable, "test stream ended")
	case <-stream.Context().Done():
		return stream.Context().Err()
	}
}

func (f *fakeIdentities) open() chan *policypb.WatchIdentitiesResponse {
	session := make(chan *policypb.WatchIdentitiesResponse)
	f.sessions <- session
	return session
}

// startView runs an Identity view over a fake PolicyService until the test ends. The view turns stale
// grace after its stream breaks.
func startView(t *testing.T, grace time.Duration) (*identitycache.Cache, *fakeIdentities) {
	t.Helper()
	fake := &fakeIdentities{sessions: make(chan chan *policypb.WatchIdentitiesResponse)}
	server := grpc.NewServer()
	policypb.RegisterPolicyServiceServer(server, fake)
	view, err := identitycache.New(policypb.NewPolicyServiceClient(grpcserver.ConnectInMemory(t, server)), grace)
	if err != nil {
		t.Fatal(err)
	}
	kubeapiserver.RunUntilCleanup(t, func(ctx context.Context) { _ = view.Run(ctx) })
	return view, fake
}

func viewed(name, uid string) *policypb.Identity {
	return &policypb.Identity{Identity: &policypb.PolicyResourceIdentity{Name: name, Uid: uid}}
}

func openingOf(identities ...*policypb.Identity) []*policypb.WatchIdentitiesResponse {
	frames := make([]*policypb.WatchIdentitiesResponse, 0, len(identities)+1)
	for _, identity := range identities {
		frames = append(frames, &policypb.WatchIdentitiesResponse{Frame: &policypb.WatchIdentitiesResponse_Upsert{Upsert: identity}})
	}
	return append(frames, &policypb.WatchIdentitiesResponse{Frame: &policypb.WatchIdentitiesResponse_CaughtUp{CaughtUp: &emptypb.Empty{}}})
}

func sendFrames(session chan *policypb.WatchIdentitiesResponse, frames ...*policypb.WatchIdentitiesResponse) {
	for _, frame := range frames {
		session <- frame
	}
}

// identityGranted creates a set and a binding of the Identity named agent to it.
func (f *fixture) identityGranted(agent string) Identity {
	// The manager requires a live subject when it creates the binding. The fake
	// Identity watch below drives the reader independently of this seed record.
	seed := f.policy.CreateIdentityAndWait(f.t, agent)
	f.create(f.policySet("test-set", testRule()))
	grant := f.policyBinding("test-identity-grant", "test-set")
	grant.Spec.Subject = &resourcepb.Subject{Selector: &resourcepb.Subject_Identity{Identity: &resourcepb.IdentityRef{Name: agent}}}
	f.create(grant)
	return Identity(seed)
}

func TestACachedIdentityViewFeedsTheIndex(t *testing.T) {
	f := newFixture(t)
	agent := f.identityGranted("test-agent")
	view, fake := startView(t, 0)
	f.startWith(view)
	session := fake.open()
	f.eventually("the informers to list", func() bool { return f.index.Resolve([]string{"test-set"}).Rules() == 1 })
	if got := f.health.Status(); got.Synced {
		t.Fatalf("synced before the Identity view answered: %+v", got)
	}

	first := agent
	sendFrames(session, openingOf(viewed(first.Name, first.UID))...)
	f.eventually("the snapshot to grant", func() bool {
		return f.health.Available() && slices.Equal(grantedBindings(f.index.Grants(first)), []string{"test-identity-grant"})
	})

	// A same-named successor replaces the first incarnation.
	second := Identity{Name: "test-agent", UID: "test-uid-2"}
	sendFrames(session, &policypb.WatchIdentitiesResponse{Frame: &policypb.WatchIdentitiesResponse_Upsert{Upsert: viewed(second.Name, second.UID)}})
	f.eventually("the successor to be observed without inheriting the grant", func() bool {
		return f.index.KnowsIdentity(second) && len(f.index.Grants(second)) == 0
	})
	if got := f.index.Grants(first); len(got) != 0 {
		t.Errorf("the replaced incarnation still holds %v", grantedBindings(got))
	}

	sendFrames(session, &policypb.WatchIdentitiesResponse{Frame: &policypb.WatchIdentitiesResponse_Removed{
		Removed: &policypb.PolicyResourceIdentity{Name: second.Name, Uid: second.UID},
	}})
	f.eventually("the removed Identity to grant nothing", func() bool { return !f.index.KnowsIdentity(second) && len(f.index.Grants(second)) == 0 })
}

func TestAStaleIdentityViewMakesTheRulesUnavailableAndGrantsNoIdentity(t *testing.T) {
	f := newFixture(t)
	agent := f.identityGranted("test-agent")
	view, fake := startView(t, 0)
	f.startWith(view)
	session := fake.open()
	sendFrames(session, openingOf(viewed(agent.Name, agent.UID))...)
	f.eventually("the first sync", func() bool { return f.health.Available() && len(f.index.Grants(agent)) == 1 })

	close(session)
	f.eventually("the view to turn unavailable", func() bool { return !f.health.Available() })
	failure, failing := f.health.Status().Failing[Identities]
	if !failing || failure.Error != identitycache.ErrStale.Error() {
		t.Errorf("failing = %+v, want identities failing with ErrStale", f.health.Status().Failing)
	}
	if got := f.index.Grants(agent); len(got) != 0 {
		t.Errorf("a stale view granted %v", grantedBindings(got))
	}
	if got := f.index.KnownGrants(agent); len(got) != 1 || !f.index.KnowsIdentity(agent) {
		t.Errorf("a watch outage lost the last observation: %v", grantedBindings(got))
	}

	sendFrames(fake.open(), openingOf()...)
	f.eventually("the resynced view to observe the deletion", func() bool {
		return f.health.Available() && !f.index.KnowsIdentity(agent) && len(f.index.KnownGrants(agent)) == 0
	})
}

// Many updates between the feed's reads must not be lost: the index ends at the view's final state.
func TestRapidIdentityUpdatesLeaveTheIndexAtTheFinalView(t *testing.T) {
	f := newFixture(t)
	agent := f.identityGranted("test-agent")
	view, fake := startView(t, time.Minute)
	f.startWith(view)
	session := fake.open()
	sendFrames(session, openingOf(viewed(agent.Name, agent.UID))...)
	f.eventually("the first grant", func() bool { return f.health.Available() && len(f.index.Grants(agent)) == 1 })

	const successors = 200
	for n := 1; n <= successors; n++ {
		sendFrames(session, &policypb.WatchIdentitiesResponse{Frame: &policypb.WatchIdentitiesResponse_Upsert{Upsert: viewed("test-agent", fmt.Sprintf("test-uid-%d", n))}})
	}
	final := Identity{Name: "test-agent", UID: fmt.Sprintf("test-uid-%d", successors)}
	f.eventually("the index to hold the final incarnation", func() bool {
		return f.index.KnowsIdentity(final) && len(f.index.Grants(final)) == 0
	})
	if f.index.KnowsIdentity(Identity{Name: "test-agent", UID: "test-uid-199"}) {
		t.Error("index still knows the penultimate incarnation")
	}
	if got := f.index.Grants(agent); len(got) != 0 {
		t.Errorf("a superseded incarnation still holds %v", grantedBindings(got))
	}
}

// A view that expires its grace turns stale with no frame at all; the reader must still notice.
func TestAViewTurningStaleByGraceExpiryMakesTheRulesUnavailableWithoutAFrame(t *testing.T) {
	f := newFixture(t)
	agent := f.identityGranted("test-agent")
	view, fake := startView(t, 100*time.Millisecond)
	f.startWith(view)
	session := fake.open()
	sendFrames(session, openingOf(viewed(agent.Name, agent.UID))...)
	f.eventually("the first sync", func() bool { return f.health.Available() && len(f.index.Grants(agent)) == 1 })

	close(session) // No frame follows and no replacement session opens until the view is stale.
	f.eventually("the expired view to turn unavailable", func() bool { return !f.health.Available() })
	if failure, failing := f.health.Status().Failing[Identities]; !failing || failure.Error != identitycache.ErrStale.Error() {
		t.Errorf("failing = %+v, want identities failing with ErrStale", f.health.Status().Failing)
	}
	if got := f.index.Grants(agent); len(got) != 0 {
		t.Errorf("a stale view granted %v", grantedBindings(got))
	}

	sendFrames(fake.open(), openingOf(viewed(agent.Name, agent.UID))...)
	f.eventually("the resynced view to grant again", func() bool { return f.health.Available() && len(f.index.Grants(agent)) == 1 })
}

func TestWatchPolicyRefusesANilIdentityView(t *testing.T) {
	_, err := WatchPolicy(NewWatches(watchhealth.New()), &faults{}, "test-unused", nil)
	if err == nil {
		t.Fatal("WatchPolicy accepted a nil Identity view")
	}
}
