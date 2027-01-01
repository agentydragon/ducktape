package main

import (
	"context"
	"crypto/x509"
	"testing"
	"time"

	historypb "github.com/agentydragon/ducktape/agentplane/history_service/api/history_servicepb"
	"github.com/agentydragon/ducktape/agentplane/history_service/api/journalproof"
	session_ingresspb "github.com/agentydragon/ducktape/agentplane/history_service/api/session_ingresspb"
	"github.com/agentydragon/ducktape/agentplane/history_service/historyconfig"
	"github.com/agentydragon/ducktape/agentplane/history_service/internal/storage"
	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	"github.com/agentydragon/ducktape/agentplane/identity/auth/delegationconfig"
	"github.com/agentydragon/ducktape/agentplane/identity/auth/listener/listenerconfig"
	workloadauthtesting "github.com/agentydragon/ducktape/agentplane/identity/auth/testing"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	"github.com/agentydragon/ducktape/agentplane/net/peertls/peertlsconfig"
	peertlstesting "github.com/agentydragon/ducktape/agentplane/net/peertls/testing"
	"github.com/agentydragon/ducktape/agentplane/policy/api/policypb"
	"github.com/agentydragon/ducktape/agentplane/policy/client/identitycache"
	policyservicetesting "github.com/agentydragon/ducktape/agentplane/policy/testing/policyservice"
	"github.com/agentydragon/ducktape/agentplane/postgres/background/backgroundconfig"
	eventlogpb "github.com/agentydragon/ducktape/agentplane/proto/event_log"
	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"
	sessionpb "github.com/agentydragon/ducktape/agentplane/proto/session"
	"github.com/agentydragon/ducktape/agentplane/testing/grpcmethods"
	"github.com/agentydragon/ducktape/agentplane/testing/grpcserver"
	"github.com/agentydragon/ducktape/agentplane/testing/listenertest"
	"github.com/agentydragon/ducktape/agentplane/testing/postgres"
	"github.com/google/uuid"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	healthpb "google.golang.org/grpc/health/grpc_health_v1"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/durationpb"
)

// svidConfig configures History with a verified workload listener and its PolicyService peer.
func svidConfig(t *testing.T, ca *peertlstesting.CA) config {
	t.Helper()
	serving := ca.IssueWithUsage(t, peertls.HistoryIngressURI, x509.ExtKeyUsageServerAuth)
	return config{
		databaseURL: integrationDatabase.URL,
		settings: &historyconfig.Settings{
			Rpc: &listenerconfig.Listener{
				ListenAddress: proto.String("0.0.0.0:8080"),
				Tls:           &listenerconfig.TLS{CertFile: proto.String(serving.CertFile), KeyFile: proto.String(serving.KeyFile)},
				Spiffe:        &listenerconfig.SpiffeAuth{CaFile: proto.String(serving.CAFile)},
			},
			ServiceCallerMethods: &historyconfig.ServiceCallerMethods{
				Callers: map[string]*historyconfig.ServiceCallerMethods_Grant{
					peertls.AppURI: {Methods: []string{
						historypb.HistoryService_GetSessionSummary_FullMethodName,
						historypb.HistoryService_ReadSessionEvents_FullMethodName,
						historypb.HistoryService_ReadSessionObservations_FullMethodName,
						historypb.HistoryService_WatchSessionSummaries_FullMethodName,
					}},
				},
			},
			Ingress: &historyconfig.Ingress{
				CommitEntryLimit: proto.Int32(128), CommitByteLimit: proto.Int32(1 << 20), FrameQueueLimit: proto.Int32(16),
				WriterNamespaces: []string{"test-environment-namespace"},
			},
			RequestTimeout: durationpb.New(15 * time.Second), MigrationTimeout: durationpb.New(time.Minute),
			FoldInterval: durationpb.New(time.Hour), WatchLease: durationpb.New(5 * time.Minute),
			BackgroundMigrations: &backgroundconfig.Runner{
				Lease: durationpb.New(time.Minute), LockTimeout: durationpb.New(time.Second),
				BatchDelay: durationpb.New(0), PassDelay: durationpb.New(0), Poll: durationpb.New(time.Second),
				MaxRetainedWalBytes: proto.Int64(1 << 30), StatusInterval: durationpb.New(time.Second),
			},
			FollowLimits: &historyconfig.FollowLimits{Entries: proto.Int32(128), Settlements: proto.Int32(128), MaxBytes: proto.Int32(1 << 20)},
		},
	}
}

// policyServiceSettings is the `policy_service` block naming peer's target, files and peers.
func policyServiceSettings(peer identitycache.Peer) *peertlsconfig.PolicyServicePeer {
	return &peertlsconfig.PolicyServicePeer{
		Target: proto.String(peer.Target),
		Tls: &peertlsconfig.ClientTLS{
			CaFile: proto.String(peer.TLS.CAFile), ServerUri: proto.String(peer.TLS.ServerURI),
			CertFile: proto.String(peer.TLS.CertFile), KeyFile: proto.String(peer.TLS.KeyFile),
			ClientUri: proto.String(peer.TLS.ClientURI),
		},
	}
}

// startWithSVIDs serves History with workload certificates from ca enabled on its listener.
func startWithSVIDs(t *testing.T, ca *peertlstesting.CA, policy *policyservicetesting.Fixture, tune func(*config)) running {
	t.Helper()
	return startWithIdentities(t, ca, policy, newRunner(t, policy), policy.View(), tune)
}

// newRunner creates, through policy, the Identity workload that pushes to History.
func newRunner(t *testing.T, policy *policyservicetesting.Fixture) workloadauthtesting.Workload {
	t.Helper()
	return workloadauthtesting.NewWorkload(t, kube, policy, "test-environment-namespace", "history-runner-"+uuid.NewString()[:8])
}

// startWithIdentities is startWithSVIDs resolving Identities through identities.
func startWithIdentities(t *testing.T, ca *peertlstesting.CA, policy *policyservicetesting.Fixture, workload workloadauthtesting.Workload, identities identityView, tune func(*config)) running {
	t.Helper()
	c := svidConfig(t, ca)
	c.settings.PolicyService = policyServiceSettings(policy.Peer())
	if tune != nil {
		tune(&c)
	}
	connection, err := c.policyService().Dial()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = connection.Close() })
	policyClient := policypb.NewPolicyServiceClient(connection)
	rpcListener := listenertest.Loopback(t)
	server := grpcserver.StartService(t, callDeadline, func(ctx context.Context) error {
		return serve(ctx, c, rpcListener, policyClient, identities, nil, nil)
	})
	address := rpcListener.Addr().String()
	readerConnection := ca.Connect(t, address, peertls.AppURI, peertls.HistoryIngressURI)
	ingressConnection := ca.Connect(t, address, workload.URI, peertls.HistoryIngressURI)
	return running{
		rpcAddress: address,
		reads:      historypb.NewHistoryServiceClient(readerConnection),
		health:     healthpb.NewHealthClient(readerConnection),
		ingress:    session_ingresspb.NewSessionJournalIngressClient(ingressConnection),
		runner:     &identitypb.Identity{Name: workload.Identity.Name, Uid: string(workload.Identity.UID)},
		stop:       server.Stop,
	}
}

func TestSharedListenerPreservesHistoryReadAndWriterPolicies(t *testing.T) {
	policy := newPolicyFixture(t)
	workload := workloadauthtesting.NewWorkload(t, kube, policy, "test-environment-namespace", "svid-"+uuid.NewString())
	ca := peertlstesting.NewCA(t)
	service := startWithSVIDs(t, ca, policy, func(c *config) {
		c.settings.PolicyService = policyServiceSettings(policy.Peer())
	})
	ctx, cancel := context.WithTimeout(t.Context(), callDeadline)
	defer cancel()
	_, err := service.reads.GetSessionSummary(ctx, &historypb.GetSessionSummaryRequest{SessionId: uuid.NewString()})
	// The explicitly granted App SVID reads through the shared production listener.
	if status.Code(err) != codes.NotFound {
		t.Fatalf("backend reader: %v", err)
	}
	conn := ca.Connect(t, service.rpcAddress, workload.URI, peertls.HistoryIngressURI)
	_, err = historypb.NewHistoryServiceClient(conn).GetSessionSummary(ctx, &historypb.GetSessionSummaryRequest{SessionId: uuid.NewString()})
	if status.Code(err) != codes.NotFound {
		t.Fatalf("an Identity SVID read outside its retained Sessions: %v", err)
	}
	journal := session_ingresspb.NewSessionJournalIngressClient(conn)
	push, err := journal.Push(ctx)
	if err != nil {
		t.Fatal(err)
	}
	sessionID := uuid.NewString()
	if err := push.Send(&session_ingresspb.PushRequest{Frame: &session_ingresspb.PushRequest_Announce{Announce: &sessionpb.Attached{SessionId: sessionID}}}); err != nil {
		t.Fatal(err)
	}
	if err := push.Send(&session_ingresspb.PushRequest{Frame: &session_ingresspb.PushRequest_Entry{Entry: journalEntry(1)}}); err != nil {
		t.Fatal(err)
	}
	for {
		ack, err := push.Recv()
		if err != nil {
			t.Fatal(err)
		}
		if ack.GetCursor() == 1 {
			break
		}
	}
	for name, attempt := range map[string]context.Context{
		"mixed bearer": metadata.AppendToOutgoingContext(ctx, "authorization", "Bearer "+readerToken),
		"delegation":   metadata.AppendToOutgoingContext(ctx, auth.DelegationMetadataKey, "forged"),
	} {
		stream, err := journal.Push(attempt)
		if err != nil {
			t.Fatal(err)
		}
		_, err = stream.Recv()
		if status.Code(err) != codes.Unauthenticated {
			t.Fatalf("%s: %v", name, err)
		}
	}
	noClientCertificate, err := (&peertls.ClientTLS{CAFile: ca.RootFile, ServerURI: peertls.HistoryIngressURI}).Credentials()
	if err != nil {
		t.Fatal(err)
	}
	bareConnection := grpcserver.NewClient(t, service.rpcAddress, grpc.WithTransportCredentials(noClientCertificate))
	barePush, err := session_ingresspb.NewSessionJournalIngressClient(bareConnection).Push(
		metadata.AppendToOutgoingContext(ctx, "authorization", "Bearer "+writerToken),
	)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := barePush.Recv(); status.Code(err) != codes.Unauthenticated {
		t.Fatalf("bearer-only Push: %v", err)
	}
}

const testPolicyNamespace = "test-policies"

// newPolicyFixture admits History's workload lookup over credentials in test-environment-namespace.
func newPolicyFixture(t *testing.T) *policyservicetesting.Fixture {
	t.Helper()
	policy := policyservicetesting.NewWithWorkloadReader(
		t, testPolicyNamespace, peertls.HistoryIngressURI, peertls.HistoryIngressURI, []string{"test-environment-namespace"},
	)
	return policy
}

// gatedIdentities becomes current when current closes.
type gatedIdentities struct {
	identityView
	current <-chan struct{}
}

func (g gatedIdentities) WaitCurrent(ctx context.Context) error {
	select {
	case <-g.current:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// A workload that connects the moment History reports SERVING must find its Identity view current, so History
// reports NOT_SERVING until the view is.
func TestTheServiceIsNotServingUntilItsIdentityViewIsCurrent(t *testing.T) {
	current := make(chan struct{})
	policy := newPolicyFixture(t)
	runner := newRunner(t, policy)
	service := startWithIdentities(t, peertlstesting.NewCA(t), policy, runner, gatedIdentities{policy.View(), current}, nil)
	ctx, cancel := context.WithCancel(callContext(t))
	defer cancel()
	watch := watchHealth(ctx, t, service, "")
	if first, err := watch.Recv(); err != nil || first.GetStatus() != healthpb.HealthCheckResponse_NOT_SERVING {
		t.Fatalf("before its Identity view is current: %v, %v; want NOT_SERVING", first, err)
	}
	close(current)
	awaitHealth(t, watch, healthpb.HealthCheckResponse_SERVING)
}

// An Identity SVID reads exactly the Sessions retained as executing as its Identity incarnation: not
// another Identity's, and not its predecessor's once a same-named successor replaces it.
func TestAnIdentitySVIDReadsTheSessionsItsIdentityExecuted(t *testing.T) {
	ca := peertlstesting.NewCA(t)
	policy := newPolicyFixture(t)
	first := workloadauthtesting.NewWorkload(t, kube, policy, "test-environment-namespace", "test-first-"+uuid.NewString()[:8])
	other := workloadauthtesting.NewWorkload(t, kube, policy, "test-environment-namespace", "test-other-"+uuid.NewString()[:8])
	runner := newRunner(t, policy)
	service := startWithIdentities(t, ca, policy, runner, policy.View(), nil)
	firstConnection := ca.Connect(t, service.rpcAddress, first.URI, peertls.HistoryIngressURI)
	ctx, cancel := context.WithTimeout(t.Context(), callDeadline)
	defer cancel()

	sessionID := uuid.New()
	push, err := session_ingresspb.NewSessionJournalIngressClient(firstConnection).Push(ctx)
	if err != nil {
		t.Fatal(err)
	}
	announce := &sessionpb.Attached{
		SessionId:         sessionID.String(),
		ExecutionIdentity: &identitypb.Identity{Name: first.Identity.Name, Uid: string(first.Identity.UID)},
	}
	for _, frame := range []*session_ingresspb.PushRequest{
		{Frame: &session_ingresspb.PushRequest_Announce{Announce: announce}},
		{Frame: &session_ingresspb.PushRequest_Entry{Entry: journalEntry(1)}},
	} {
		if err := push.Send(frame); err != nil {
			t.Fatal(err)
		}
	}
	for acknowledged := uint64(0); acknowledged < 1; {
		ack, err := push.Recv()
		if err != nil {
			t.Fatalf("the Environment Runtime's push ended unacknowledged: %v", err)
		}
		acknowledged = ack.GetCursor()
	}

	read := func(connection *grpc.ClientConn) error {
		_, err := historypb.NewHistoryServiceClient(connection).ReadSessionEvents(ctx, &historypb.ReadSessionEventsRequest{SessionId: sessionID.String(), Limit: 10})
		return err
	}
	if err := read(firstConnection); err != nil {
		t.Fatalf("an Identity could not read the Session it executed: %v", err)
	}
	if err := read(ca.Connect(t, service.rpcAddress, other.URI, peertls.HistoryIngressURI)); status.Code(err) != codes.NotFound {
		t.Fatalf("another Identity read the Session: %v", err)
	}

	successor := policy.ReplaceIdentityAndWait(t, first.Identity)
	successorWorkload := workloadauthtesting.NewWorkloadForIdentity(t, kube, policy, "test-environment-namespace", "test-successor-"+uuid.NewString()[:8], successor)
	// The view has the successor, so its credential is authenticated and reads nothing of its predecessor's.
	if err := read(ca.Connect(t, service.rpcAddress, successorWorkload.URI, peertls.HistoryIngressURI)); status.Code(err) != codes.NotFound {
		t.Fatalf("a same-named successor Identity read its predecessor's Session: %v", err)
	}
}

// Exercise the production listener wiring, not a test-owned TLS server. Service certificates
// prove the peer while the read allowlist remains the authority for each method.
func TestSharedListenerAdmitsOnlyGrantedServiceReaders(t *testing.T) {
	ca := peertlstesting.NewCA(t)
	service := startWithSVIDs(t, ca, newPolicyFixture(t), func(c *config) {
		c.settings.ServiceCallerMethods = &historyconfig.ServiceCallerMethods{
			Callers: map[string]*historyconfig.ServiceCallerMethods_Grant{
				peertls.AppURI: {Methods: []string{historypb.HistoryService_GetSessionSummary_FullMethodName}},
			},
		}
		c.settings.ServiceDelegation = &delegationconfig.ServiceDelegation{
			Actors:  []*delegationconfig.ServiceDelegator{{SpiffeId: proto.String(peertls.ActionsURI)}},
			Methods: []string{historypb.HistoryService_ReadSessionEvents_FullMethodName},
		}
	})
	for _, attempt := range []struct {
		name   string
		uri    string
		bearer bool
		want   codes.Code
	}{
		{"granted App", peertls.AppURI, false, codes.NotFound},
		{"ungranted service", peertls.GitHubObserverURI, false, codes.PermissionDenied},
		{"delegation actor without an effective Identity", peertls.ActionsURI, false, codes.PermissionDenied},
		{"mixed bearer cannot rescue ungranted peer", peertls.GitHubObserverURI, true, codes.Unauthenticated},
	} {
		t.Run(attempt.name, func(t *testing.T) {
			security, err := ca.IssueClientTLS(t, attempt.uri, peertls.HistoryIngressURI).Credentials()
			if err != nil {
				t.Fatal(err)
			}
			conn, err := grpc.NewClient(service.rpcAddress, grpc.WithTransportCredentials(security))
			if err != nil {
				t.Fatal(err)
			}
			defer conn.Close()
			ctx, cancel := context.WithTimeout(t.Context(), callDeadline)
			defer cancel()
			if attempt.bearer {
				ctx = metadata.AppendToOutgoingContext(ctx, "authorization", "Bearer "+readerToken)
			}
			client := historypb.NewHistoryServiceClient(conn)
			sessionID := uuid.NewString()
			if attempt.uri == peertls.ActionsURI {
				_, err := client.ReadSessionEvents(ctx, &historypb.ReadSessionEventsRequest{SessionId: sessionID, Limit: 10})
				if status.Code(err) != codes.PermissionDenied {
					t.Fatalf("delegator calling a delegated method directly: %v", err)
				}
				return
			}
			_, err = client.GetSessionSummary(ctx, &historypb.GetSessionSummaryRequest{SessionId: sessionID})
			if status.Code(err) != attempt.want {
				t.Fatalf("service reader: got %v, want %v", err, attempt.want)
			}
			if attempt.want == codes.NotFound {
				_, err = client.ReadSessionEvents(ctx, &historypb.ReadSessionEventsRequest{SessionId: sessionID, Limit: 10})
				if status.Code(err) != codes.PermissionDenied {
					t.Fatalf("ungranted RPC for a granted reader: %v", err)
				}
			}
		})
	}
}

func TestJournalMaintenanceRequiresDirectSamplerAndExactRetainedBinding(t *testing.T) {
	ca := peertlstesting.NewCA(t)
	policy := newPolicyFixture(t)
	runner := newRunner(t, policy)
	dsn := integrationDatabase.Clone(t)
	service := startWithSVIDs(t, ca, policy, func(c *config) {
		c.databaseURL = dsn
		c.settings.Ingress.SamplerServiceActor = proto.String(peertls.CentralSamplerURI)
		c.settings.Ingress.AllowSamplerProtection = proto.Bool(true)
	})
	connect := func(uri string) *grpc.ClientConn {
		return ca.Connect(t, service.rpcAddress, uri, peertls.HistoryIngressURI)
	}
	ctx := callContext(t)
	sampler := connect(peertls.CentralSamplerURI)
	for _, method := range grpcmethods.Of(session_ingresspb.SamplerJournalRetentionService_ServiceDesc) {
		for _, tc := range []struct {
			name string
			ctx  context.Context
			conn *grpc.ClientConn
			want codes.Code
		}{
			{"reader", ctx, connect(peertls.AppURI), codes.PermissionDenied},
			{"runner", ctx, connect(runner.URI), codes.Unauthenticated},
			{"delegated", metadata.AppendToOutgoingContext(ctx, auth.DelegationMetadataKey, "unexpected"), sampler, codes.PermissionDenied},
			{"direct with empty request", ctx, sampler, codes.InvalidArgument},
		} {
			if err := method.Call(tc.ctx, tc.conn); status.Code(err) != tc.want {
				t.Errorf("%s as %s: %v, want %s", method.Name, tc.name, err, tc.want)
			}
		}
	}

	db := postgres.Open(t, dsn)
	store := storage.NewStore(db, storage.Options{})
	// No live Policy identity exists for the retained UID.
	identity := storage.Identity{UID: uuid.NewString()}
	executor := storage.Environment{UID: uuid.NewString()}
	seed := func(writer string) string {
		t.Helper()
		id := uuid.New()
		if _, err := store.BindServiceWriter(ctx, id, storage.ServiceWriter{SPIFFEID: writer}, executor, &identity); err != nil {
			t.Fatal(err)
		}
		if _, err := store.Append(ctx, id, []*eventlogpb.EventEntry{journalEntry(1)}); err != nil {
			t.Fatal(err)
		}
		return id.String()
	}
	req := &session_ingresspb.SamplerJournalBinding{
		SessionId: seed(peertls.CentralSamplerURI), SourceId: journalEntry(1).GetOrigin().GetSourceId(),
		ExecutionIdentity: &identitypb.Identity{Uid: identity.UID},
		Executor:          &identitypb.EnvironmentTarget{Namespace: "test", Name: "executor", Uid: executor.UID},
	}
	retention := session_ingresspb.NewSamplerJournalRetentionServiceClient(sampler)
	initialResponse, err := retention.GetProtection(ctx, &session_ingresspb.GetProtectionRequest{Binding: req})
	initial := initialResponse.GetProtection()
	if err != nil || initial.GetStoreId() == "" || initial.GetProtectedThrough() != 0 || initial.GetLastCursor() != 1 || initial.GetSealed() {
		t.Fatalf("initial protection = %v, err=%v", initial, err)
	}
	digest, err := journalproof.DigestV1(journalEntry(1))
	if err != nil {
		t.Fatal(err)
	}
	protect := func(r *session_ingresspb.SamplerJournalBinding) (*session_ingresspb.ProtectPrefixResponse, error) {
		return retention.ProtectPrefix(ctx, &session_ingresspb.ProtectPrefixRequest{
			Binding: r, StoreId: initial.StoreId, EntrySha256V1: [][]byte{digest},
		})
	}
	req.ExecutionIdentity.Name = "old-identity-label"
	req.Executor.Name = "old-environment-label"
	if _, err := retention.GetProtection(ctx, &session_ingresspb.GetProtectionRequest{Binding: req}); err != nil {
		t.Fatalf("changed labels with the same UIDs: %v", err)
	}
	otherWriter, missing := seed(peertls.AppURI), uuid.NewString()
	for name, change := range map[string]func(*session_ingresspb.SamplerJournalBinding){
		"missing":      func(r *session_ingresspb.SamplerJournalBinding) { r.SessionId = missing },
		"other writer": func(r *session_ingresspb.SamplerJournalBinding) { r.SessionId = otherWriter },
		"source":       func(r *session_ingresspb.SamplerJournalBinding) { r.SourceId = "other" },
		"Identity UID": func(r *session_ingresspb.SamplerJournalBinding) { r.ExecutionIdentity.Uid = uuid.NewString() },
		"executor":     func(r *session_ingresspb.SamplerJournalBinding) { r.Executor.Uid = uuid.NewString() },
	} {
		wrong := proto.CloneOf(req)
		change(wrong)
		if _, err := protect(wrong); status.Code(err) != codes.PermissionDenied {
			t.Errorf("protect %s: %v, want PermissionDenied", name, err)
		}
		if _, err := retention.GetProtection(ctx, &session_ingresspb.GetProtectionRequest{Binding: wrong}); status.Code(err) != codes.PermissionDenied {
			t.Errorf("status %s: %v, want PermissionDenied", name, err)
		}
	}
	var created bool
	if err := db.QueryRowContext(ctx, "SELECT EXISTS(SELECT FROM session_history WHERE id=$1)", missing).Scan(&created); err != nil || created {
		t.Fatalf("lookup created a Session: %t, err=%v", created, err)
	}
	for range 2 {
		proof, err := protect(req)
		p := proof.GetProtection()
		if err != nil || proof.GetVerifiedThrough() != 1 || p.GetProtectedThrough() != 1 || p.GetStoreId() != initial.StoreId ||
			!proto.Equal(p.GetBinding(), req) || p.GetWriterServiceUri() != peertls.CentralSamplerURI {
			t.Fatalf("retained proof = %v, err=%v", proof, err)
		}
	}
}
