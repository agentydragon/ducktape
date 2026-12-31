package admin

import (
	"context"
	"errors"
	"maps"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	egressadminpb "github.com/agentydragon/ducktape/agentplane/egress/api/egress_adminpb"
	"github.com/agentydragon/ducktape/agentplane/egress/internal/decision"
	"github.com/agentydragon/ducktape/agentplane/egress/internal/history"
	"github.com/agentydragon/ducktape/agentplane/egress/internal/policy"
	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	"github.com/agentydragon/ducktape/agentplane/policy/api/policypb"
	resourcepb "github.com/agentydragon/ducktape/agentplane/policy/api/resourcev1"
	delegationpb "github.com/agentydragon/ducktape/agentplane/proto/delegation"
	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"
	"github.com/agentydragon/ducktape/agentplane/testing/channeltest"
	"github.com/agentydragon/ducktape/agentplane/testing/grpcmethods"
	"github.com/agentydragon/ducktape/agentplane/testing/grpcstream"

	"github.com/google/uuid"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"
)

// changingDecisions serves the records it was last given.
type changingDecisions struct {
	mu      sync.Mutex
	records []decision.Record
}

func (c *changingDecisions) Recent(context.Context, decision.Subject) ([]decision.Record, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.records, nil
}

func (c *changingDecisions) ByEventIDs(_ context.Context, eventIDs []uuid.UUID) ([]decision.Record, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	var records []decision.Record
	for _, record := range c.records {
		if slices.Contains(eventIDs, record.EventID) {
			records = append(records, record)
		}
	}
	return records, nil
}

func (*changingDecisions) Readable(context.Context) error { return nil }

func (*changingDecisions) Window() history.Window {
	return history.Window{Retention: 24 * time.Hour, Capacity: 2}
}

func (c *changingDecisions) set(records ...decision.Record) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.records = records
}

// followOnTicks follows as history.Changes does: it calls changed on subscribing and then once per
// tick, and reports on settled after each call returns.
func followOnTicks(ticks <-chan []uuid.UUID, settled chan<- struct{}) fakeChanges {
	return func(ctx context.Context, _ decision.Subject, changed func(history.Change) error) error {
		if err := changed(history.Initial{}); err != nil {
			settled <- struct{}{}
			return err
		}
		settled <- struct{}{}
		for {
			select {
			case eventIDs := <-ticks:
				if err := changed(history.Events{EventIDs: eventIDs}); err != nil {
					settled <- struct{}{}
					return err
				}
				settled <- struct{}{}
			case <-ctx.Done():
				return ctx.Err()
			}
		}
	}
}

// noWorkload refuses every workload caller, as the proxy's authenticator refuses a caller without a live SVID.
type noWorkload struct{}

func (noWorkload) ResolveSubject(context.Context) (auth.Subject, error) {
	return nil, status.Error(codes.Unauthenticated, "no workload SVID")
}

// workload is the Identity every certificate-free caller resolves to.
type workload struct{ uid string }

func (w workload) ResolveSubject(context.Context) (auth.Subject, error) {
	return auth.IdentityPrincipal{Identity: auth.Identity{Name: "test-agent", UID: w.uid}}, nil
}

func serveGRPC(t *testing.T, options ServiceOptions) (egressadminpb.EgressAdminServiceClient, *Service) {
	t.Helper()
	service := NewService(options)
	methods, err := Methods([]string{peertls.AppURI}, noWorkload{})
	if err != nil {
		t.Fatal(err)
	}
	connection := grpcmethods.ServeTLSWithTimeout(t, 0, peertls.EgressProxyURI, methods, func(server *grpc.Server) {
		egressadminpb.RegisterEgressAdminServiceServer(server, service)
	}, peertls.AppURI)
	return egressadminpb.NewEgressAdminServiceClient(grpcmethods.AsCaller(connection, peertls.AppURI)), service
}

func ofSubject(namespace, name string) *egressadminpb.DecisionFilter {
	return &egressadminpb.DecisionFilter{Scope: &egressadminpb.DecisionFilter_Subject{
		Subject: &identitypb.ServiceAccount{Namespace: namespace, Name: name},
	}}
}

func ofExactIdentity(uid string) *egressadminpb.DecisionFilter {
	return &egressadminpb.DecisionFilter{Scope: &egressadminpb.DecisionFilter_IdentityUid{IdentityUid: uid}}
}

var unauthenticated = &egressadminpb.DecisionFilter{Scope: &egressadminpb.DecisionFilter_Unauthenticated{
	Unauthenticated: &egressadminpb.Unauthenticated{},
}}

func TestEveryRPCAdmitsOnlyAllowedCallers(t *testing.T) {
	methods, err := Methods([]string{peertls.AppURI}, noWorkload{})
	if err != nil {
		t.Fatal(err)
	}
	register := func(server *grpc.Server) {
		egressadminpb.RegisterEgressAdminServiceServer(server, egressadminpb.UnimplementedEgressAdminServiceServer{})
	}
	connection := grpcmethods.ServeTLSWithTimeout(t, 0, peertls.EgressProxyURI, methods, register, peertls.AppURI, peertls.GitHubObserverURI)
	for _, method := range grpcmethods.Of(egressadminpb.EgressAdminService_ServiceDesc) {
		t.Run(method.Name, func(t *testing.T) {
			// The stand-in servicer answers Unimplemented to a call the policy admitted.
			for _, test := range []struct {
				name   string
				caller string
				ctx    context.Context
				want   codes.Code
			}{
				{"no certificate", "", context.Background(), codes.Unauthenticated},
				{"bearer alone", "", metadata.AppendToOutgoingContext(context.Background(), "authorization", "Bearer test-token"), codes.Unauthenticated},
				{"service not allowed", peertls.GitHubObserverURI, context.Background(), codes.PermissionDenied},
				{"allowed", peertls.AppURI, context.Background(), codes.Unimplemented},
				{"certificate with bearer", peertls.AppURI, metadata.AppendToOutgoingContext(context.Background(), "authorization", "Bearer test-token"), codes.Unauthenticated},
			} {
				if got := status.Code(method.Call(grpcmethods.Caller(test.ctx, test.caller), connection)); got != test.want {
					t.Errorf("%s: %v, want %v", test.name, got, test.want)
				}
			}
			unlisted := maps.Clone(methods)
			delete(unlisted, method.Name)
			unlistedConn := grpcmethods.ServeTLSWithTimeout(t, 0, peertls.EgressProxyURI, unlisted, register, peertls.AppURI)
			if got := status.Code(method.Call(grpcmethods.Caller(t.Context(), peertls.AppURI), unlistedConn)); got != codes.PermissionDenied {
				t.Errorf("unlisted, an allowed caller got %v", got)
			}
		})
	}
}

func TestListDecisionsReadsTheSelectedSubject(t *testing.T) {
	subject := decision.ServiceAccount{Namespace: "test-namespace", Name: "test-workload"}
	binding, policy, address, rule := "test-binding", "test-policy", "203.0.113.7", 2
	refusal := decision.NoRule
	admitted := record(subject)
	admitted.Binding, admitted.Policy, admitted.Rule, admitted.Address, admitted.Substituted = &binding, &policy, &rule, &address, true
	admitted.Impersonated = &decision.ServiceAccount{Namespace: "test-accounts", Name: "test-account"}
	refused := record(subject)
	refused.Outcome, refused.Reason = decision.Deny, &refusal
	store := &fakeDecisions{records: []decision.Record{admitted, refused}}
	client, _ := serveGRPC(t, ServiceOptions{Decisions: store})

	exactIdentity := ofExactIdentity("identity-uid")
	response, err := client.ListDecisions(context.Background(), &egressadminpb.ListDecisionsRequest{Filter: ofSubject("test-namespace", "test-workload")})
	if err != nil {
		t.Fatal(err)
	}
	want := []*egressadminpb.Decision{
		{
			EventId: admitted.EventID.String(), At: timestamppb.New(started), Method: "GET", Host: "example.test", Port: 443,
			Outcome: egressadminpb.Decision_OUTCOME_ALLOW, Binding: &binding, Policy: &policy,
			Rule: proto.Int32(2), Address: &address, Substituted: true,
			Impersonated: &identitypb.ServiceAccount{Namespace: "test-accounts", Name: "test-account"},
		},
		{
			EventId: refused.EventID.String(), At: timestamppb.New(started), Method: "GET", Host: "example.test", Port: 443,
			Outcome: egressadminpb.Decision_OUTCOME_DENY, Reason: egressadminpb.Decision_REASON_NO_RULE.Enum(),
		},
	}
	if len(response.GetDecisions()) != len(want) {
		t.Fatalf("got %v, want %v", response.GetDecisions(), want)
	}
	for i := range want {
		if !proto.Equal(response.GetDecisions()[i], want[i]) {
			t.Errorf("decision %d: got %v, want %v", i, response.GetDecisions()[i], want[i])
		}
	}

	for _, filter := range []*egressadminpb.DecisionFilter{unauthenticated, exactIdentity} {
		if _, err := client.ListDecisions(context.Background(), &egressadminpb.ListDecisionsRequest{Filter: filter}); err != nil {
			t.Fatal(err)
		}
	}
	if len(store.asked) != 3 || store.asked[0] != subject || store.asked[1] != nil ||
		store.asked[2] != (decision.Identity{UID: "identity-uid"}) {
		t.Fatalf("asked for %v", store.asked)
	}
}

func TestOnlyAnActionDelegatingAnEgressAdminReadsOtherDecisions(t *testing.T) {
	operator := &identitypb.Identity{Name: "test-egress-operator", Uid: uuid.NewString()}
	index := policy.NewIndex()
	index.Health.MarkSynced()
	index.Admins.PutIdentity(operator.GetUid())
	setUID := uuid.NewString()
	putGrant := func(service resourcepb.AdminAccess_Service) {
		index.Admins.PutPolicySet(&policypb.PolicySet{
			Identity: &policypb.PolicyResourceIdentity{Name: "test-service-admin", Uid: setUID},
			Spec: &resourcepb.PolicySetSpec{Grants: []*resourcepb.Grant{{
				Permission: &resourcepb.Grant_Admin{Admin: &resourcepb.AdminAccess{Services: []resourcepb.AdminAccess_Service{service}}},
			}}},
		})
	}
	index.Admins.PutBinding(&policypb.PolicyBinding{
		Identity: &policypb.PolicyResourceIdentity{Name: "test-operator-admin"},
		Spec: &resourcepb.PolicyBindingSpec{
			Subject:       &resourcepb.Subject{Selector: &resourcepb.Subject_Identity{Identity: &resourcepb.IdentityRef{Uid: operator.GetUid()}}},
			PolicySetRefs: []*resourcepb.SetReference{{Uid: setUID}},
		},
	})
	methods, err := Methods([]string{peertls.ActionsURI}, workload{uid: operator.GetUid()})
	if err != nil {
		t.Fatal(err)
	}
	methods, err = methods.WithServiceDelegation([]string{egressadminpb.EgressAdminService_ListDecisions_FullMethodName},
		[]auth.ServiceDelegator{{SPIFFEID: peertls.ActionsURI}, {SPIFFEID: peertls.GitHubObserverURI}}, oneIdentity{operator})
	if err != nil {
		t.Fatal(err)
	}
	service := NewService(ServiceOptions{Decisions: &changingDecisions{}, Credentials: index})
	conn := grpcmethods.ServeTLSWithTimeout(t, time.Second, peertls.EgressProxyURI, methods, func(server *grpc.Server) {
		egressadminpb.RegisterEgressAdminServiceServer(server, service)
	}, peertls.ActionsURI, peertls.GitHubObserverURI)
	delegated := func(envelope *delegationpb.Delegation, actor string) context.Context {
		t.Helper()
		envelope.EffectiveCaller = &delegationpb.Delegation_Identity{Identity: operator}
		encoded, err := auth.MarshalDelegation(envelope)
		if err != nil {
			t.Fatal(err)
		}
		return grpcmethods.Caller(metadata.AppendToOutgoingContext(t.Context(), auth.DelegationMetadataKey, string(encoded)), actor)
	}
	action := &delegationpb.Delegation{Provenance: &delegationpb.Delegation_Action{Action: &delegationpb.ActionProvenance{
		RequestId: uuid.NewString(), ExecutionId: uuid.NewString(),
	}}}
	session := &delegationpb.Delegation{Provenance: &delegationpb.Delegation_Session{Session: &delegationpb.SessionProvenance{SessionId: uuid.NewString()}}}
	asAdmin := delegated(action, peertls.ActionsURI)
	client := egressadminpb.NewEgressAdminServiceClient(conn)
	filter := ofSubject("test-egress", "test-foreign")
	list := func(ctx context.Context, filter *egressadminpb.DecisionFilter, want codes.Code) {
		t.Helper()
		_, err := client.ListDecisions(ctx, &egressadminpb.ListDecisionsRequest{Filter: filter})
		if got := status.Code(err); got != want {
			t.Errorf("ListDecisions: got %v, want %v", err, want)
		}
	}

	putGrant(resourcepb.AdminAccess_SERVICE_HISTORY)
	list(asAdmin, filter, codes.PermissionDenied)
	putGrant(resourcepb.AdminAccess_SERVICE_EGRESS)
	list(asAdmin, filter, codes.OK)
	list(delegated(action, peertls.GitHubObserverURI), filter, codes.PermissionDenied)
	list(delegated(session, peertls.ActionsURI), filter, codes.PermissionDenied)
	list(t.Context(), filter, codes.PermissionDenied)
	index.Admins.DeleteBinding("test-operator-admin")
	list(asAdmin, filter, codes.PermissionDenied)
	list(asAdmin, ofExactIdentity(operator.GetUid()), codes.OK)
	list(grpcmethods.Caller(t.Context(), peertls.ActionsURI), filter, codes.OK)
}

type oneIdentity struct{ identity *identitypb.Identity }

func (i oneIdentity) GetIdentityName(_ context.Context, uid string) (string, bool, error) {
	return i.identity.GetName(), uid == i.identity.GetUid(), nil
}

func (i oneIdentity) GetIdentityUID(_ context.Context, name string) (string, bool, error) {
	return i.identity.GetUid(), name == i.identity.GetName(), nil
}

func TestAWorkloadReadsItsOwnDecisionsAndHealth(t *testing.T) {
	const own = "test-own-identity-uid"
	methods, err := Methods([]string{peertls.AppURI}, workload{uid: own})
	if err != nil {
		t.Fatal(err)
	}
	store := &fakeDecisions{}
	service := NewService(ServiceOptions{Decisions: store})
	connection := grpcmethods.ServeTLSWithTimeout(t, 0, peertls.EgressProxyURI, methods, func(server *grpc.Server) {
		egressadminpb.RegisterEgressAdminServiceServer(server, service)
	}, peertls.AppURI)
	client := egressadminpb.NewEgressAdminServiceClient(connection)
	ctx := grpcmethods.Caller(t.Context(), "")

	if _, err := client.ListDecisions(ctx, &egressadminpb.ListDecisionsRequest{Filter: ofExactIdentity(own)}); err != nil {
		t.Fatal(err)
	}
	if len(store.asked) != 1 || store.asked[0] != (decision.Identity{UID: own}) {
		t.Fatalf("asked for %v", store.asked)
	}
	for _, filter := range []*egressadminpb.DecisionFilter{ofExactIdentity("test-other-identity-uid"), ofSubject("test-namespace", "test-workload"), unauthenticated} {
		_, err := client.ListDecisions(ctx, &egressadminpb.ListDecisionsRequest{Filter: filter})
		if status.Code(err) != codes.PermissionDenied {
			t.Errorf("ListDecisions(%v): %v, want PermissionDenied", filter, err)
		}
	}

	// Health is admitted; the streams stay with the configured services.
	stub := grpcmethods.ServeTLSWithTimeout(t, 0, peertls.EgressProxyURI, methods, func(server *grpc.Server) {
		egressadminpb.RegisterEgressAdminServiceServer(server, egressadminpb.UnimplementedEgressAdminServiceServer{})
	}, peertls.AppURI)
	for _, method := range grpcmethods.Of(egressadminpb.EgressAdminService_ServiceDesc) {
		want := codes.Unimplemented
		if strings.HasPrefix(method.Name, "/agentplane.egress.EgressAdminService/Watch") {
			want = codes.Unauthenticated
		}
		if got := status.Code(method.Call(ctx, stub)); got != want {
			t.Errorf("%s: %v, want %v", method.Name, got, want)
		}
	}
}

func TestFilterMustSelectAWholeSubjectOrTheUnauthenticated(t *testing.T) {
	store := &fakeDecisions{}
	client, _ := serveGRPC(t, ServiceOptions{Decisions: store})

	for name, filter := range map[string]*egressadminpb.DecisionFilter{
		"absent":                nil,
		"empty":                 {},
		"no name":               ofSubject("test-namespace", ""),
		"no namespace":          ofSubject("", "test-workload"),
		"neither":               ofSubject("", ""),
		"exact identity no UID": ofExactIdentity(""),
	} {
		_, err := client.ListDecisions(context.Background(), &egressadminpb.ListDecisionsRequest{Filter: filter})
		if status.Code(err) != codes.InvalidArgument {
			t.Errorf("%s: %v", name, err)
		}
	}
	if len(store.asked) != 0 {
		t.Fatalf("history read for a filter that selects nothing: %v", store.asked)
	}
}

func TestHistoryFailureIsExplicitAndPrivate(t *testing.T) {
	store := &fakeDecisions{err: errors.New("test private exception must not escape")}
	ticks, settled := make(chan []uuid.UUID), make(chan struct{}, 4)
	client, _ := serveGRPC(t, ServiceOptions{Decisions: store, WindowSubscriberQueue: 16, Changes: followOnTicks(ticks, settled)})

	_, listed := client.ListDecisions(context.Background(), &egressadminpb.ListDecisionsRequest{Filter: unauthenticated})
	stream, err := client.WatchDecisions(context.Background(), &egressadminpb.WatchDecisionsRequest{Filter: unauthenticated})
	if err != nil {
		t.Fatal(err)
	}
	_, watched := stream.Recv()
	for name, err := range map[string]error{"ListDecisions": listed, "WatchDecisions": watched} {
		if status.Code(err) != codes.Unavailable || strings.Contains(status.Convert(err).Message(), "test private exception") {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestWatchSendsTheListOnSubscribingAndOnlyWhenItChanges(t *testing.T) {
	older, newer := record(nil), record(nil)
	older.At, newer.At = time.Now().Add(-3*time.Minute), time.Now().Add(-time.Minute)
	store := &changingDecisions{records: []decision.Record{older, newer}}
	ticks, settled := make(chan []uuid.UUID), make(chan struct{}, 4)
	client, _ := serveGRPC(t, ServiceOptions{Decisions: store, WindowSubscriberQueue: 16, Changes: followOnTicks(ticks, settled)})
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	stream, err := client.WatchDecisions(ctx, &egressadminpb.WatchDecisionsRequest{Filter: unauthenticated})
	if err != nil {
		t.Fatal(err)
	}
	if opening := grpcstream.Opening(t, stream); len(opening) != 2 {
		t.Fatalf("opening = %v, want the two records", opening)
	}
	<-settled
	// An unchanged read sends nothing.
	ticks <- nil
	<-settled
	late := record(nil)
	late.At = older.At.Add(time.Minute)
	store.set(older, newer, late)
	ticks <- []uuid.UUID{late.EventID}
	if removed := grpcstream.Recv(t, stream).GetRemoved(); removed.GetEventId() != older.EventID.String() {
		t.Fatalf("removed = %v, want the evicted %s", removed, older.EventID)
	}
	if added := grpcstream.Upsert(t, stream); added.GetEventId() != late.EventID.String() {
		t.Fatalf("upsert = %v, want the late commit %s", added, late.EventID)
	}
	if frame := grpcstream.Recv(t, stream); frame.GetCaughtUp() == nil {
		t.Fatalf("frame after the change = %v, want caught_up", frame)
	}
}

func TestDrainEndsOpenWatches(t *testing.T) {
	ticks, settled := make(chan []uuid.UUID), make(chan struct{}, 4)
	client, service := serveGRPC(t, ServiceOptions{Decisions: &changingDecisions{}, WindowSubscriberQueue: 16, Changes: followOnTicks(ticks, settled)})
	stream, err := client.WatchDecisions(context.Background(), &egressadminpb.WatchDecisionsRequest{Filter: unauthenticated})
	if err != nil {
		t.Fatal(err)
	}

	if opening := grpcstream.Opening(t, stream); len(opening) != 0 {
		t.Fatalf("opening = %v, want an empty window", opening)
	}
	service.Drain()
	if frame := grpcstream.Recv(t, stream); frame.GetReconnectRequired() == nil {
		t.Fatalf("frame on drain = %v, want reconnect_required", frame)
	}
	grpcstream.WantEnd(t, "WatchDecisions", stream, codes.OK)
}

type blockedDecisionsWatch struct {
	grpc.ServerStream
	ctx          context.Context
	started      chan struct{}
	finished     chan struct{}
	release      <-chan struct{}
	startOnce    sync.Once
	finishedOnce sync.Once
}

func (w *blockedDecisionsWatch) Context() context.Context { return w.ctx }

func (w *blockedDecisionsWatch) Send(*egressadminpb.WatchDecisionsResponse) error {
	w.startOnce.Do(func() { close(w.started) })
	<-w.release
	w.finishedOnce.Do(func() { close(w.finished) })
	return nil
}

func TestWatchDecisionsEndsBlockedWrite(t *testing.T) {
	for _, tc := range []struct {
		name    string
		end     string
		timeout time.Duration
		want    codes.Code
	}{
		{name: "write timeout", timeout: 25 * time.Millisecond, want: codes.DeadlineExceeded},
		{name: "drain", end: "drain", want: codes.OK},
		{name: "caller cancellation", end: "cancel", want: codes.Canceled},
	} {
		t.Run(tc.name, func(t *testing.T) {
			changes := fakeChanges(func(_ context.Context, _ decision.Subject, changed func(history.Change) error) error {
				return changed(history.Initial{})
			})
			_, service := serveGRPC(t, ServiceOptions{WatchWriteTimeout: tc.timeout, Decisions: &changingDecisions{}, WindowSubscriberQueue: 16, Changes: changes})
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			release := make(chan struct{})

			stream := &blockedDecisionsWatch{
				ctx: ctx, started: make(chan struct{}), finished: make(chan struct{}), release: release,
			}
			defer func() {
				close(release)
				channeltest.ClosedWithin(t, 5*time.Second, stream.finished, "blocked Send completion after release")
			}()
			done := make(chan error, 1)
			go func() {
				done <- service.watchDecisions(&egressadminpb.WatchDecisionsRequest{Filter: unauthenticated}, stream, func(context.Context) error { return nil })
			}()
			channeltest.ClosedWithin(t, 5*time.Second, stream.started, "WatchDecisions initial write")

			switch tc.end {
			case "drain":
				service.Drain()
			case "cancel":
				cancel()
			}
			select {
			case err := <-done:
				if got := status.Code(err); got != tc.want {
					t.Fatalf("WatchDecisions() error = %v, code %s; want %s", err, got, tc.want)
				}
			case <-time.After(2 * time.Second):
				t.Fatal("blocked send did not return the handler")
			}
		})
	}
}

// recordingDecisionsWatch receives frames without a transport, for exercising the handler's
// authorization and feed lifecycle independently of the token review cache.
type recordingDecisionsWatch struct {
	grpc.ServerStream
	ctx    context.Context
	frames chan *egressadminpb.WatchDecisionsResponse
}

func (w *recordingDecisionsWatch) Context() context.Context { return w.ctx }
func (w *recordingDecisionsWatch) Send(frame *egressadminpb.WatchDecisionsResponse) error {
	w.frames <- frame
	return nil
}

func TestWatchRevalidatesWhileFeedIsQuiet(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	changes := fakeChanges(func(ctx context.Context, _ decision.Subject, changed func(history.Change) error) error {
		if err := changed(history.Initial{}); err != nil {
			return err
		}
		<-ctx.Done()
		return ctx.Err()
	})
	service := NewService(ServiceOptions{Decisions: &changingDecisions{}, WindowSubscriberQueue: 16, Changes: changes})
	stream := &recordingDecisionsWatch{ctx: ctx, frames: make(chan *egressadminpb.WatchDecisionsResponse, 1)}
	var reviews int
	done := make(chan error, 1)
	go func() {
		done <- service.watchDecisions(&egressadminpb.WatchDecisionsRequest{Filter: unauthenticated}, stream, func(context.Context) error {
			reviews++
			if reviews > 1 {
				return status.Error(codes.PermissionDenied, "revoked")
			}
			return nil
		})
	}()
	select {
	case frame := <-stream.frames:
		if frame.GetCaughtUp() == nil {
			t.Fatalf("first frame = %v, want the empty window's caught_up", frame)
		}
	case <-time.After(time.Second):
		t.Fatal("no opening")
	}
	select {
	case err := <-done:
		if status.Code(err) != codes.PermissionDenied {
			t.Fatalf("got %v, want permission denied", err)
		}
	case <-time.After(7 * time.Second):
		t.Fatal("quiet watch did not revalidate")
	}
}

func TestWatchFailsWhenHistoryFeedEnds(t *testing.T) {
	changes := fakeChanges(func(_ context.Context, _ decision.Subject, changed func(history.Change) error) error {
		return changed(history.Initial{})
	})
	client, _ := serveGRPC(t, ServiceOptions{Decisions: &changingDecisions{}, WindowSubscriberQueue: 16, Changes: changes})
	stream, err := client.WatchDecisions(context.Background(), &egressadminpb.WatchDecisionsRequest{Filter: unauthenticated})
	if err != nil {
		t.Fatal(err)
	}
	if opening := grpcstream.Opening(t, stream); len(opening) != 0 {
		t.Fatalf("opening = %v, want an empty window", opening)
	}
	_, err = stream.Recv()
	if status.Code(err) != codes.Unavailable {
		t.Fatalf("feed ended with %v, want unavailable", err)
	}
}

func TestReasonOfNamesStoredReasonsAndAnUnnamedOneAsUnknown(t *testing.T) {
	for reason, want := range map[decision.Reason]egressadminpb.Decision_Reason{
		decision.NoRule:                 egressadminpb.Decision_REASON_NO_RULE,
		decision.ImpersonationForbidden: egressadminpb.Decision_REASON_IMPERSONATION_FORBIDDEN,
		"test-unnamed-reason":           egressadminpb.Decision_REASON_UNKNOWN,
	} {
		if got := reasonOf(reason); got != want {
			t.Errorf("reasonOf(%q) = %v, want %v", reason, got, want)
		}
	}
}
