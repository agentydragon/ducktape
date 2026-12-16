package ingress

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	eventlogpb "github.com/agentydragon/ducktape/agentplane/proto/event_log"
	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"

	"github.com/agentydragon/ducktape/agentplane/eventblock"
	harnesshostpb "github.com/agentydragon/ducktape/agentplane/harness_host/harnesshostpb"
	historypb "github.com/agentydragon/ducktape/agentplane/history_service/api/history/history_servicepb"
	session_ingresspb "github.com/agentydragon/ducktape/agentplane/history_service/api/ingress/session_ingresspb"
	"github.com/agentydragon/ducktape/agentplane/history_service/internal/storage"
	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	workloadauthtesting "github.com/agentydragon/ducktape/agentplane/identity/auth/testing"
	transport "github.com/agentydragon/ducktape/agentplane/net/peertls"
	transporttesting "github.com/agentydragon/ducktape/agentplane/net/peertls/testing"
	policyservice "github.com/agentydragon/ducktape/agentplane/policy_controller/testing/policyservice"
	sessionpb "github.com/agentydragon/ducktape/agentplane/proto/session"
	"github.com/agentydragon/ducktape/agentplane/sampler/historyexport"
	"github.com/agentydragon/ducktape/agentplane/sampler/migrations"
	"github.com/agentydragon/ducktape/agentplane/sampler/protocol"
	"github.com/agentydragon/ducktape/agentplane/sampler/testing/exporttest"
	"github.com/agentydragon/ducktape/agentplane/testing/grpcserver"
	"github.com/agentydragon/ducktape/agentplane/testing/postgres"
	"github.com/google/uuid"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
)

type samplerExportPlan struct {
	holdAckCursor       uint64
	holdInitialAck      bool
	holdIncomingCursor  uint64
	failAfterCleanClose bool

	ackHeld          chan struct{}
	releaseAck       chan struct{}
	incomingHeld     chan struct{}
	releaseInput     chan struct{}
	ackSignalOnce    sync.Once
	ackReleaseOnce   sync.Once
	inputSignalOnce  sync.Once
	inputReleaseOnce sync.Once

	mu      sync.Mutex
	entries int
	batches int
}

func newSamplerExportPlan(holdAckCursor, holdIncomingCursor uint64, failAfterCleanClose bool) *samplerExportPlan {
	return &samplerExportPlan{
		holdAckCursor:       holdAckCursor,
		holdIncomingCursor:  holdIncomingCursor,
		failAfterCleanClose: failAfterCleanClose,
		ackHeld:             make(chan struct{}),
		releaseAck:          make(chan struct{}),
		incomingHeld:        make(chan struct{}),
		releaseInput:        make(chan struct{}),
	}
}

func (p *samplerExportPlan) releaseAcknowledgement() {
	p.ackReleaseOnce.Do(func() { close(p.releaseAck) })
}

func (p *samplerExportPlan) releaseIncoming() {
	p.inputReleaseOnce.Do(func() { close(p.releaseInput) })
}

func (p *samplerExportPlan) entriesReceived() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.entries
}

type samplerExportIngressServer struct {
	session_ingresspb.UnimplementedSessionJournalIngressServer
	service *Service
	plans   []*samplerExportPlan
	pushes  atomic.Int32
	// admissions records how the middleware admitted each push, in call order.
	mu         sync.Mutex
	admissions []auth.Admission
}

func (s *samplerExportIngressServer) Push(stream grpc.BidiStreamingServer[session_ingresspb.PushFrame, session_ingresspb.Acknowledgement]) error {
	admission, err := auth.Admitted(stream.Context())
	if err != nil {
		return err
	}
	s.mu.Lock()
	s.admissions = append(s.admissions, admission)
	s.mu.Unlock()
	index := int(s.pushes.Add(1)) - 1
	if index >= len(s.plans) {
		return status.Error(codes.Internal, "unexpected sampler export call")
	}
	plan := s.plans[index]
	err = s.service.Push(&samplerExportStream{BidiStreamingServer: stream, plan: plan})
	if err == nil && plan.failAfterCleanClose {
		return status.Error(codes.Unavailable, "test interrupted completion after History accepted the snapshot")
	}
	return err
}

type samplerExportStream struct {
	grpc.BidiStreamingServer[session_ingresspb.PushFrame, session_ingresspb.Acknowledgement]
	plan *samplerExportPlan
}

func (s *samplerExportStream) Send(ack *session_ingresspb.Acknowledgement) error {
	if (s.plan.holdInitialAck && ack.GetCursor() == 0) || (s.plan.holdAckCursor > 0 && ack.GetCursor() == s.plan.holdAckCursor) {
		s.plan.ackSignalOnce.Do(func() { close(s.plan.ackHeld) })
		select {
		case <-s.plan.releaseAck:
		case <-s.Context().Done():
			return s.Context().Err()
		}
	}
	return s.BidiStreamingServer.Send(ack)
}

func (s *samplerExportStream) Recv() (*session_ingresspb.PushFrame, error) {
	frame, err := s.BidiStreamingServer.Recv()
	if err != nil || frame == nil {
		return frame, err
	}
	entries := frame.GetBatch().GetEntries()
	if frame.GetEntry() != nil {
		entries = []*eventlogpb.EventEntry{frame.GetEntry()}
	}
	if len(entries) > 0 {
		s.plan.mu.Lock()
		s.plan.entries += len(entries)
		if frame.GetBatch() != nil {
			s.plan.batches++
		}
		s.plan.mu.Unlock()
		if s.plan.holdIncomingCursor > 0 && entries[0].GetCursor() == s.plan.holdIncomingCursor {
			s.plan.inputSignalOnce.Do(func() { close(s.plan.incomingHeld) })
			select {
			case <-s.plan.releaseInput:
			case <-s.Context().Done():
				return nil, s.Context().Err()
			}
		}
	}
	return frame, err
}

type samplerExportFixture struct {
	history   *storage.Store
	historyDB *sql.DB
	source    *exporttest.Source
	target    string
	tls       *transport.ClientTLS
	// identity is a live Identity the sampler may act for; ingress records how each push was admitted.
	identity workloadauthtesting.Workload
	// policy serves the Identity view the ingress resolves through.
	policy  *policyservice.Fixture
	ingress *samplerExportIngressServer
}

const samplerExportPolicyNamespace = "test-sampler-export-policies"

func newSamplerExportFixture(t *testing.T, plans ...*samplerExportPlan) samplerExportFixture {
	t.Helper()
	return newSamplerExportFixtureWithOptions(t, storage.Options{SettleDeltas: true}, plans...)
}

func newSamplerExportFixtureWithOptions(t *testing.T, options storage.Options, plans ...*samplerExportPlan) samplerExportFixture {
	t.Helper()
	ctx := t.Context()

	historyDB := postgres.Open(t, integrationDatabase.Clone(t))
	history := storage.NewStore(historyDB, options)

	// The package fixture is migrated for History. Give Sampler its own clone and remove that clone's
	// public schema so its clean-database migration does not mistake History relations for old Sampler data.
	samplerDB := postgres.Open(t, integrationDatabase.Clone(t))
	if _, err := samplerDB.ExecContext(ctx, "DROP SCHEMA public CASCADE"); err != nil {
		t.Fatal(err)
	}
	if _, err := samplerDB.ExecContext(ctx, "CREATE SCHEMA public"); err != nil {
		t.Fatal(err)
	}
	if err := migrations.Up(ctx, samplerDB); err != nil {
		t.Fatal(err)
	}
	samplerSource := exporttest.New(samplerDB, 30*time.Second)

	ca := transporttesting.NewCA(t)
	serverCredentials := ca.Issue(t, transport.HistoryIngressURI)
	serverTLS, err := serverCredentials.WorkloadServerTLSConfigWithServices(transport.HistoryIngressURI, false)
	if err != nil {
		t.Fatal(err)
	}
	exportTLS := ca.IssueClientTLS(t, transport.CentralSamplerURI, transport.HistoryIngressURI)
	service := &Service{
		CommitEntryLimit: 128, CommitByteLimit: 1 << 20, FrameQueueLimit: 16,
		History: history, SilenceLimit: 30 * time.Second,
		SamplerServiceActor: transport.CentralSamplerURI,
	}
	// Push as deployed: runners use live workload SVIDs and the central sampler is an exact service
	// SVID that may delegate the live Identity a Session executes as.
	policy := policyservice.New(t, samplerExportPolicyNamespace, transport.SessionsURI)
	named := workloadauthtesting.NewWorkload(t, kube, policy, testNamespace, "test-export-identity-"+uuid.NewString()[:8])
	identities := policy.View()
	svids := policy.SVIDResolver(t, []string{testNamespace}, identities)
	pushRule, err := auth.AnySubject(svids).AllowServiceCallers([]string{transport.CentralSamplerURI})
	if err != nil {
		t.Fatal(err)
	}
	pushRule, err = pushRule.AllowServiceDelegationFrom([]auth.ServiceDelegator{{SPIFFEID: transport.CentralSamplerURI}}, identities)
	if err != nil {
		t.Fatal(err)
	}
	maintenanceRule, err := auth.Services([]string{transport.CentralSamplerURI})
	if err != nil {
		t.Fatal(err)
	}
	methods := auth.Methods{
		session_ingresspb.SessionJournalIngress_Push_FullMethodName:             pushRule,
		session_ingresspb.HTTPBodyMaintenance_GetHTTPBodyHandoff_FullMethodName: maintenanceRule,
		session_ingresspb.SamplerJournalRetention_GetProtection_FullMethodName:  maintenanceRule,
		session_ingresspb.SamplerJournalRetention_ProtectPrefix_FullMethodName:  maintenanceRule,
	}
	server := grpc.NewServer(append(methods.ServerOptions(admissionTimeout), grpc.Creds(credentials.NewTLS(serverTLS)))...)
	ingressServer := &samplerExportIngressServer{service: service, plans: plans}
	session_ingresspb.RegisterSessionJournalIngressServer(server, ingressServer)
	session_ingresspb.RegisterHTTPBodyMaintenanceServer(server, &HTTPBodyMaintenance{History: history, RequestTimeout: callDeadline})
	session_ingresspb.RegisterSamplerJournalRetentionServer(server, &SamplerJournalRetention{History: history, RequestTimeout: callDeadline, AllowProtect: true})
	address := grpcserver.Serve(t, server)

	return samplerExportFixture{
		history: history, historyDB: historyDB, source: samplerSource, target: address, tls: exportTLS,
		identity: named, policy: policy, ingress: ingressServer,
	}
}

func (f samplerExportFixture) openSession(t *testing.T) string {
	t.Helper()
	return f.openSessionExecutingAs(t, &identitypb.Identity{Name: f.identity.Identity.Name, Uid: string(f.identity.Identity.UID)})
}

// openSessionExecutingAs opens a Session the Dispatcher recorded as executing as identity.
func (f samplerExportFixture) openSessionExecutingAs(t *testing.T, identity *identitypb.Identity) string {
	t.Helper()
	return f.openSessionWithAPI(t, identity, protocol.APIStyleResponses)
}

func (f samplerExportFixture) openSessionWithAPI(t *testing.T, identity *identitypb.Identity, api protocol.APIStyle) string {
	t.Helper()
	platformInstructions := "Fixture Agentplane platform guidance."
	executorUID := uuid.NewString()
	sessionID, err := f.source.CreateSession(t.Context(), &harnesshostpb.CreateSessionRequest{
		SessionId: uuid.NewString(),
		Spec: &sessionpb.SessionSpec{
			Placement: &sessionpb.SessionPlacement{Kind: &sessionpb.SessionPlacement_CentralSamplerV1{CentralSamplerV1: &sessionpb.CentralSamplerV1Placement{
				ExecutorEnvironment: &sessionpb.ExactEnvironment{Name: "test-execution-sandbox", Uid: executorUID},
			}}},
			Model: "test-model-initial",
			Cwd:   "/test-workspace",
		},
		ExecutionIdentity: identity,
	}, testNamespace, api, &platformInstructions)
	if err != nil {
		t.Fatal(err)
	}
	return sessionID
}

var samplerTestPaging = historyexport.Paging{PageEntries: 16, PagesPerTurn: 16}

func startSamplerExport(ctx context.Context, f samplerExportFixture, sessionID string) <-chan error {
	return startSamplerExportWithPaging(ctx, f, sessionID, samplerTestPaging)
}

func startSamplerExportWithPaging(ctx context.Context, f samplerExportFixture, sessionID string, paging historyexport.Paging) <-chan error {
	done := make(chan error, 1)
	go func() {
		done <- historyexport.ExportSession(ctx, f.source.Outbox(), sessionID, f.target, "", f.tls, paging)
	}()
	return done
}

func waitSamplerExportSignal(t *testing.T, signal <-chan struct{}, name string) {
	t.Helper()
	timer := time.NewTimer(callDeadline)
	defer timer.Stop()
	select {
	case <-signal:
	case <-timer.C:
		t.Fatalf("timed out waiting for %s", name)
	}
}

func samplerExportResult(t *testing.T, done <-chan error) error {
	t.Helper()
	timer := time.NewTimer(callDeadline)
	defer timer.Stop()
	select {
	case err := <-done:
		return err
	case <-timer.C:
		t.Fatal("sampler export did not finish before its deadline")
		return nil
	}
}

func exportSamplerHistoryThrough(t *testing.T, f samplerExportFixture, sessionID string, sourceCursor uint64) {
	t.Helper()
	id, err := uuid.Parse(sessionID)
	if err != nil {
		t.Fatal(err)
	}

	// Each call sends at most one configured scheduling quantum.
	// Bound retries from the expected source cursor and require each call to move
	// History forward so a broken exporter cannot leave this test looping.
	eventsPerExportQuantum := uint64(samplerTestPaging.PageEntries * samplerTestPaging.PagesPerTurn)
	maxQuanta := int((sourceCursor+eventsPerExportQuantum-1)/eventsPerExportQuantum) + 1
	var retainedCursor uint64
	for quantum := 0; quantum < maxQuanta; quantum++ {
		if retainedCursor == sourceCursor {
			return
		}
		if retainedCursor > sourceCursor {
			t.Fatalf("History retained cursor %d beyond sampler source cursor %d", retainedCursor, sourceCursor)
		}

		ctx, cancel := context.WithTimeout(t.Context(), callDeadline)
		t.Cleanup(cancel)
		err = samplerExportResult(t, startSamplerExport(ctx, f, sessionID))
		cancel()
		if err != nil {
			t.Fatalf("export sampler history through cursor %d (quantum %d): %v", sourceCursor, quantum+1, err)
		}
		after, err := f.history.ReadPage(t.Context(), id, 0, 1000)
		if err != nil {
			t.Fatal(err)
		}
		if after.GetLastCursor() <= retainedCursor {
			t.Fatalf("sampler export quantum %d made no History progress: cursor %d", quantum+1, retainedCursor)
		}
		retainedCursor = after.GetLastCursor()
	}
	page, err := f.history.ReadPage(t.Context(), id, 0, 1000)
	if err != nil {
		t.Fatal(err)
	}
	t.Fatalf("History retained cursor %d after %d export quanta, want sampler source cursor %d", page.GetLastCursor(), maxQuanta, sourceCursor)
}

func samplerExportContext(t *testing.T) (context.Context, context.CancelFunc) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), callDeadline)
	t.Cleanup(cancel)
	return ctx, cancel
}

func assertSamplerHistoryMatchesSource(t *testing.T, f samplerExportFixture, sessionID string, model string) uint64 {
	t.Helper()
	id, err := uuid.Parse(sessionID)
	if err != nil {
		t.Fatal(err)
	}
	source := f.source.Outbox()
	cursor, err := source.CurrentCursor(t.Context(), sessionID)
	if err != nil {
		t.Fatal(err)
	}
	events, err := source.Events(t.Context(), sessionID, 0, 4096)
	if err != nil {
		t.Fatal(err)
	}
	page, err := f.history.ReadPage(t.Context(), id, 0, 1000)
	if err != nil {
		t.Fatal(err)
	}
	if len(page.GetEntries()) != len(events) {
		t.Fatalf("History has %d events, Sampler has %d", len(page.GetEntries()), len(events))
	}
	for index, entry := range events {
		if entry.GetCursor() != uint64(index+1) || !proto.Equal(entry, page.GetEntries()[index]) {
			t.Fatalf("History event %d = %v, want exact Sampler event %v", index+1, page.GetEntries()[index], entry)
		}
	}
	attached := page.GetFeedState().GetAttached()
	if attached == nil || attached.GetLastCursor() != cursor || attached.GetSpec().GetModel() != model {
		t.Fatalf("History attachment = %v, want cursor %d and model %q", attached, cursor, model)
	}
	return cursor
}

func assertSamplerExportCheckpoint(t *testing.T, f samplerExportFixture, sessionID string, want *uint64) {
	t.Helper()
	got, err := f.source.Outbox().Checkpoint(t.Context(), sessionID, f.target)
	if err != nil {
		t.Fatal(err)
	}
	if (got == nil) != (want == nil) || (got != nil && *got != *want) {
		t.Fatalf("export checkpoint = %v, want %v", got, want)
	}
}

func assertSamplerPending(t *testing.T, f samplerExportFixture, sessionID string, want bool) {
	t.Helper()
	pending, err := f.source.Outbox().PendingSessions(t.Context(), f.target, "", 10, false)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, session := range pending {
		found = found || session.ID == sessionID
	}
	if found != want {
		t.Fatalf("session pending=%t, want %t; pending Sessions %v", found, want, pending)
	}
}

type dropJournalProofReply struct {
	session_ingresspb.SamplerJournalRetentionClient
}

func (c dropJournalProofReply) ProtectPrefix(ctx context.Context, req *session_ingresspb.ProtectPrefixRequest, opts ...grpc.CallOption) (*session_ingresspb.ProtectPrefixResponse, error) {
	if _, err := c.SamplerJournalRetentionClient.ProtectPrefix(ctx, req, opts...); err != nil {
		return nil, err
	}
	return nil, status.Error(codes.Unavailable, "lost committed proof reply")
}

func TestBulkJournalReclamationWithHistory(t *testing.T) {
	ctx := t.Context()
	f := newSamplerExportFixtureWithOptions(t, storage.Options{SamplerServiceActor: transport.CentralSamplerURI},
		newSamplerExportPlan(0, 0, false), newSamplerExportPlan(0, 0, false))
	id := f.openSession(t)
	if err := f.source.ChangeModels(ctx, id, 6, "before-reclamation"); err != nil {
		t.Fatal(err)
	}
	original, err := f.source.Outbox().Events(ctx, id, 0, 100)
	if err != nil || len(original) <= 4 {
		t.Fatalf("original journal: %d entries, %v", len(original), err)
	}
	tail := uint64(len(original))
	exportSamplerHistoryThrough(t, f, id, tail)
	conn, err := historyexport.OpenJournalMaintenanceConn(f.target, "", f.tls, callDeadline)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	client := session_ingresspb.NewSamplerJournalRetentionClient(conn)
	floor, err := f.source.ReclaimJournal(ctx, f.historyDB, id, f.target, dropJournalProofReply{client})
	if status.Code(err) != codes.Unavailable || floor != 0 {
		t.Fatalf("lost reply left floor %d: %v", floor, err)
	}
	if n := postgres.Count(t, f.historyDB, "SELECT count(*) FROM session_history WHERE id=$1 AND protected_through=3", id); n != 1 {
		t.Fatal("History did not commit the first proof")
	}
	if events, err := f.source.Outbox().Events(ctx, id, 0, 100); err != nil || len(events) != len(original) {
		t.Fatalf("lost reply shortened Sampler journal: %d entries, %v", len(events), err)
	}
	floor, err = f.source.ReclaimJournal(ctx, f.historyDB, id, f.target, client)
	if err != nil || floor != tail-1 {
		t.Fatalf("retry through %d of %d: %v", floor, tail, err)
	}
	if _, err := f.source.Outbox().Events(ctx, id, 0, 100); !errors.Is(err, historyexport.ErrJournalReclaimed) {
		t.Fatalf("read below reclaimed floor: %v", err)
	}
	if err := f.source.ChangeModels(ctx, id, 1, "after-reclamation"); err != nil {
		t.Fatal(err)
	}
	suffix, err := f.source.Outbox().Events(ctx, id, tail, 100)
	if err != nil || len(suffix) == 0 {
		t.Fatalf("missing new events: %v", err)
	}
	want := append(original, suffix...)
	exportSamplerHistoryThrough(t, f, id, uint64(len(want)))
	page, err := f.history.ReadPage(ctx, uuid.MustParse(id), 0, 100)
	if err != nil || len(page.GetEntries()) != len(want) || page.GetFeedState().GetAttached().GetSpec().GetModel() != "after-reclamation" {
		t.Fatalf("History after reclamation: %d entries, %v", len(page.GetEntries()), err)
	}
	for i, event := range want {
		if !proto.Equal(page.GetEntries()[i], event) {
			t.Fatalf("History changed event %d", i+1)
		}
	}
}

func TestRestoredHistoryReconcilesReclaimedSamplerJournal(t *testing.T) {
	ctx := t.Context()
	replay, reannounce := newSamplerExportPlan(0, 0, false), newSamplerExportPlan(0, 0, false)
	f := newSamplerExportFixtureWithOptions(t, storage.Options{SamplerServiceActor: transport.CentralSamplerURI},
		newSamplerExportPlan(0, 0, false), newSamplerExportPlan(0, 0, false), replay, reannounce)
	id := f.openSession(t)
	sessionID := uuid.MustParse(id)
	outbox := f.source.Outbox()
	if err := f.source.ChangeModels(ctx, id, 6, "original"); err != nil {
		t.Fatal(err)
	}
	original, err := outbox.Events(ctx, id, 0, 100)
	if err != nil {
		t.Fatal(err)
	}
	tail := uint64(len(original))
	exportSamplerHistoryThrough(t, f, id, tail)
	restoreUnprotected := integrationDatabase.DumpClone(t, f.historyDB)
	conn, err := historyexport.OpenJournalMaintenanceConn(f.target, "", f.tls, callDeadline)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	client := session_ingresspb.NewSamplerJournalRetentionClient(conn)
	floor, err := f.source.ReclaimJournal(ctx, f.historyDB, id, f.target, client)
	if err != nil || floor == 0 || floor != tail-1 {
		t.Fatalf("reclaim through %d of %d: %v", floor, tail, err)
	}
	restoreProtected := integrationDatabase.DumpClone(t, f.historyDB)

	// Take a third backup between the data commit and the announcement commit.
	if err := f.source.ChangeModels(ctx, id, 1, "latest"); err != nil {
		t.Fatal(err)
	}
	suffix, err := outbox.Events(ctx, id, tail, 100)
	if err != nil || len(suffix) == 0 {
		t.Fatalf("new events: %v", err)
	}
	want := append(original, suffix...)
	latest := uint64(len(want))
	if cursor, err := f.history.Append(ctx, sessionID, suffix); err != nil || cursor != latest {
		t.Fatalf("commit data through %d: %v", cursor, err)
	}
	restoreBeforeAnnouncement := integrationDatabase.DumpClone(t, f.historyDB)
	exportSamplerHistoryThrough(t, f, id, latest)
	assertSamplerExportCheckpoint(t, f, id, &latest)
	snapshot, err := outbox.ExportSnapshot(ctx, id)
	if err != nil || snapshot.Pin == nil || snapshot.ReclaimedThrough != floor || !snapshot.ProtectionOnly {
		t.Fatalf("expected idle Sampler pinned at floor %d, got %+v: %v", floor, snapshot, err)
	}
	checkRestore := func(wantLast, wantProtected uint64) {
		t.Helper()
		p, err := client.GetProtection(ctx, snapshot.Pin.Binding)
		if err != nil || p.GetStoreId() != snapshot.Pin.StoreID || p.GetLastCursor() != wantLast ||
			p.GetProtectedThrough() != wantProtected || p.GetSnapshotCursor() != tail {
			t.Fatalf("restored History = %v, want data %d, protected %d, snapshot %d: %v", p, wantLast, wantProtected, tail, err)
		}
	}

	// Sampler keeps its floor, completed checkpoint and exact endpoint across
	// all three restores. A high data ACK alone must not start a push.
	restoreUnprotected()
	checkRestore(tail, 0)
	if err := samplerExportResult(t, startSamplerExport(ctx, f, id)); err == nil ||
		!strings.Contains(err.Error(), "History conflicts with reclaimed journal") || f.ingress.pushes.Load() != 2 {
		t.Fatalf("export against a backup without protection: %v", err)
	}
	assertSamplerExportCheckpoint(t, f, id, &latest)
	for _, tc := range []struct {
		restore         func()
		last            uint64
		plan            *samplerExportPlan
		expectedEntries int
	}{
		{restoreProtected, tail, replay, len(suffix)},
		{restoreBeforeAnnouncement, latest, reannounce, 0},
	} {
		tc.restore()
		checkRestore(tc.last, floor)
		if err := samplerExportResult(t, startSamplerExport(ctx, f, id)); err != nil {
			t.Fatal(err)
		}
		if n := tc.plan.entriesReceived(); n != tc.expectedEntries {
			t.Fatalf("pushed %d entries after restore, want %d", n, tc.expectedEntries)
		}
		page, err := f.history.ReadPage(ctx, sessionID, 0, 100)
		attached := page.GetFeedState().GetAttached()
		if err != nil || len(page.GetEntries()) != len(want) || attached.GetLastCursor() != latest || attached.GetSpec().GetModel() != "latest" {
			t.Fatalf("History after restore: %d entries, attachment %v, error %v", len(page.GetEntries()), attached, err)
		}
		for i, entry := range want {
			if !proto.Equal(entry, page.GetEntries()[i]) {
				t.Fatalf("event %d changed after restore", i+1)
			}
		}
	}
	if n := f.ingress.pushes.Load(); n != 4 {
		t.Fatalf("got %d pushes, want two initial pushes and two after restore", n)
	}
}

func TestLegacyHTTPPruningUsesLiveHistoryPrefix(t *testing.T) {
	t.Run("live", func(t *testing.T) { testLegacyHTTPPruning(t, false) })
	t.Run("retired", func(t *testing.T) { testLegacyHTTPPruning(t, true) })
}

func testLegacyHTTPPruning(t *testing.T, retire bool) {
	// Old writers keep inline bodies at both ends. Leave a second read local
	// and advance the checkpoint past the actual receiver to simulate a restore.
	f := newSamplerExportFixtureWithOptions(t, storage.Options{SamplerServiceActor: transport.CentralSamplerURI},
		newSamplerExportPlan(0, 0, false), newSamplerExportPlan(0, 0, false))
	ctx := t.Context()
	id := f.openSession(t)
	scenario, err := f.source.StartRecoveryScenario(ctx, id, "historical-handoff")
	if err != nil {
		t.Fatal(err)
	}
	defer scenario.Release(ctx)
	_, sink, err := scenario.BeginSampling(ctx)
	if err != nil {
		t.Fatal(err)
	}
	record := func(data string) uint64 {
		t.Helper()
		if err := protocol.RecordProviderEvidence(ctx, sink, protocol.WireBytes{Bytes: []byte(data)}, false); err != nil {
			t.Fatal(err)
		}
		cursor, err := f.source.Outbox().CurrentCursor(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		return cursor
	}
	first := record(": exported\n\n")
	exportSamplerHistoryThrough(t, f, id, first)
	if retire {
		f.policy.DeleteOutOfBandAndWait(t, f.identity.Identity)
		f.policy.CreateIdentityAndWait(t, f.identity.Identity.Name)
	}
	second := record(": pending\n\n")
	if err := f.source.Outbox().CommitCheckpoint(ctx, id, f.target, second); err != nil {
		t.Fatal(err)
	}
	f.source = f.source.WithHTTPBodyPolicy(f.target, false)
	probe, err := historyexport.OpenHTTPBodyHandoffProbe(f.target, "", f.tls, callDeadline)
	if err != nil {
		t.Fatal(err)
	}
	defer probe.Close()
	if err := f.source.PruneLegacyHTTPBodies(ctx, id, probe); err != nil {
		t.Fatal(err)
	}
	assertSamplerExportCheckpoint(t, f, id, &second)
	source, err := f.source.Outbox().Events(ctx, id, 0, 100)
	if err != nil {
		t.Fatal(err)
	}
	history, err := f.history.ReadPage(ctx, uuid.MustParse(id), 0, 100)
	if err != nil {
		t.Fatal(err)
	}
	if f.ingress.pushes.Load() != 1 || history.GetLastCursor() != first || uint64(len(source)) != second {
		t.Fatal("maintenance sent events or changed a journal cursor")
	}
	// Each read also appends a progress event. Select the wire records by
	// their boundary, independently of the journal's final cursor.
	var reads []uint64
	for _, entry := range source {
		if entry.GetEvent().GetBoundaryRecord().GetBoundary() == "provider_wire" {
			reads = append(reads, entry.GetCursor())
		}
	}
	if len(reads) != 2 || reads[0] > first || reads[1] <= first {
		t.Fatalf("wire cursors %v do not straddle the handoff at %d", reads, first)
	}
	exported, pending := reads[0]-1, reads[1]-1
	released := source[exported].GetEvent().GetBoundaryRecord()
	digest := sha256.Sum256([]byte(": exported\n\n"))
	if len(released.GetPayload()) != 0 || !bytes.Equal(released.GetHttpBodySha256(), digest[:]) {
		t.Fatal("Sampler did not release the acknowledged read")
	}
	if string(source[pending].GetEvent().GetBoundaryRecord().GetPayload()) != ": pending\n\n" {
		t.Fatal("Sampler lost the unacknowledged read")
	}
	if len(history.GetEntries()) != int(first) || string(history.GetEntries()[exported].GetEvent().GetBoundaryRecord().GetPayload()) != ": exported\n\n" {
		t.Fatal("Sampler maintenance changed History")
	}

	if retire {
		// The successor cannot authorize a push as the retired Identity.
		if err := samplerExportResult(t, startSamplerExport(ctx, f, id)); status.Code(err) != codes.PermissionDenied {
			t.Fatalf("export after Identity replacement = %v, want PermissionDenied", err)
		}
		return
	}

	// A normal export still delivers the pending body despite the stale local
	// checkpoint. Applying History's 'none' policy produces the same hash.
	exportSamplerHistoryThrough(t, f, id, second)
	packer, err := eventblock.NewPacker(eventblock.DefaultProfile(32))
	if err != nil {
		t.Fatal(err)
	}
	pruner := storage.NewStore(f.historyDB, storage.Options{
		SamplerServiceActor: transport.CentralSamplerURI, HTTPBodyRetention: &storage.HTTPBodyRetentionPolicy{},
		EventPackers: map[historypb.EventKind]*eventblock.Packer{historypb.EventKind_EVENT_KIND_BOUNDARY_RECORD: packer},
	})
	result, err := pruner.PruneLegacyHTTPBodies(ctx, uuid.MustParse(id), nil, true, func(context.Context, int64) error { return nil })
	if err != nil || result.Bodies != 2 {
		t.Fatalf("History cleanup = %+v, %v", result, err)
	}
	page, err := pruner.ReadPage(ctx, uuid.MustParse(id), 0, 100)
	if err != nil {
		t.Fatal(err)
	}
	if page.GetLastCursor() != second || len(page.GetEntries()) != len(source) {
		t.Fatal("History lost journal entries")
	}
	pendingDigest := sha256.Sum256([]byte(": pending\n\n"))
	expected := source[pending].GetEvent().GetBoundaryRecord()
	expected.Payload, expected.HttpBodySha256 = nil, pendingDigest[:]
	for i, entry := range page.GetEntries() {
		if !proto.Equal(entry, source[i]) {
			t.Fatalf("History and Sampler disagree at cursor %d", entry.GetCursor())
		}
	}
}

func TestSamplerHTTPBodyHandoff(t *testing.T) {
	for _, policy := range []string{"none", "7d", "indefinite", ""} {
		for _, keep := range []bool{false, true} {
			t.Run(fmt.Sprintf("keep=%t/history=%s", keep, policy), func(t *testing.T) {
				options := storage.Options{SamplerServiceActor: transport.CentralSamplerURI}
				if policy != "" {
					retention, err := storage.ParseHTTPBodyRetention(policy)
					if err != nil {
						t.Fatal(err)
					}
					options.HTTPBodyRetention = &retention
				}
				delayed := newSamplerExportPlan(0, 0, false)
				delayed.holdInitialAck = true
				defer delayed.releaseAcknowledgement()
				f := newSamplerExportFixtureWithOptions(t, options, delayed, newSamplerExportPlan(0, 0, false))
				f.source = f.source.WithHTTPBodyPolicy(f.target, keep)
				id := f.openSession(t)
				ctx := t.Context()
				scenario, err := f.source.StartRecoveryScenario(ctx, id, "handoff")
				if err != nil {
					t.Fatal(err)
				}
				defer scenario.Release(ctx)
				_, sink, err := scenario.BeginSampling(ctx)
				if err != nil {
					t.Fatal(err)
				}
				// Force a raw read even for false + none to exercise a rolling
				// deployment where the source still captures bytes.
				wire := protocol.WireBytes{Bytes: []byte(": raw diagnostic only\x00\xff\n\n")}
				if err := protocol.RecordProviderEvidence(ctx, sink, wire, false); err != nil {
					t.Fatal(err)
				}
				check := func(where string, entries []*eventlogpb.EventEntry, retained bool) {
					t.Helper()
					for _, entry := range entries {
						b := entry.GetEvent().GetBoundaryRecord()
						if b.GetBoundary() != "provider_wire" {
							continue
						}
						if b.GetMediaType() != "application/octet-stream" {
							t.Fatalf("%s received unexpected HTTP media type %q", where, b.GetMediaType())
						}
						if retained {
							if !bytes.Equal(b.GetPayload(), wire.Bytes) {
								t.Fatalf("%s lost retained body", where)
							}
						} else if len(b.GetPayload()) != 0 || len(b.GetHttpBodySha256()) == 0 {
							t.Fatalf("%s did not retain just the reference", where)
						}
						return
					}
					t.Fatalf("%s lost wire record", where)
				}
				source := f.source.Outbox()
				before, err := source.Events(ctx, id, 0, 100)
				if err != nil {
					t.Fatal(err)
				}
				check("pending sampler", before, true)
				// Hold one exporter at the initial cursor until a peer has handed
				// off the body. Its subsequent replay can carry just the digest.
				delayedCtx, _ := samplerExportContext(t)
				done := startSamplerExport(delayedCtx, f, id)
				waitSamplerExportSignal(t, delayed.ackHeld, "the first exporter's initial ACK")
				exportSamplerHistoryThrough(t, f, id, before[len(before)-1].GetCursor())
				after, err := source.Events(ctx, id, 0, 100)
				if err != nil {
					t.Fatal(err)
				}
				check("acknowledged sampler", after, keep)
				delayed.releaseAcknowledgement()
				if err := samplerExportResult(t, done); err != nil || delayed.entriesReceived() == 0 {
					t.Fatalf("concurrent replay sent %d entries, err=%v", delayed.entriesReceived(), err)
				}
				page, err := f.history.ReadPage(ctx, uuid.MustParse(id), 0, 100)
				if err != nil {
					t.Fatal(err)
				}
				check("History", page.GetEntries(), policy != "none")
			})
		}
	}
}

func TestConcurrentSamplerExportsKeepNewestSnapshotAndAcceptCumulativeAcknowledgement(t *testing.T) {
	first := newSamplerExportPlan(0, 0, false)
	first.holdInitialAck = true
	fixture := newSamplerExportFixture(t, first, newSamplerExportPlan(0, 0, false), newSamplerExportPlan(0, 0, false))
	defer first.releaseAcknowledgement()
	session := fixture.openSession(t)

	firstContext, _ := samplerExportContext(t)
	firstDone := startSamplerExport(firstContext, fixture, session)
	waitSamplerExportSignal(t, first.ackHeld, "the old export's initial History acknowledgement")
	if err := fixture.source.ChangeModels(t.Context(), session, 10, "test-model-latest"); err != nil {
		t.Fatal(err)
	}
	secondContext, _ := samplerExportContext(t)
	if err := samplerExportResult(t, startSamplerExport(secondContext, fixture, session)); err != nil {
		t.Fatalf("new export: %v", err)
	}
	first.releaseAcknowledgement()
	if err := samplerExportResult(t, firstDone); err != nil {
		t.Fatalf("old export after the new export committed: %v", err)
	}

	cursor := assertSamplerHistoryMatchesSource(t, fixture, session, "test-model-latest")
	assertSamplerExportCheckpoint(t, fixture, session, &cursor)
	assertSamplerPending(t, fixture, session, false)
}

func TestSamplerExporterContinuesConsecutivelyAfterAnAheadOfPageAcknowledgement(t *testing.T) {
	bootstrap := newSamplerExportPlan(0, 0, false)
	first := newSamplerExportPlan(0, 17, false)
	peer := newSamplerExportPlan(36, 0, false)
	fixture := newSamplerExportFixture(t, bootstrap, first, peer)
	session := fixture.openSession(t)

	if err := fixture.source.ChangeModels(t.Context(), session, 7, "test-model-bootstrap"); err != nil {
		t.Fatal(err)
	}
	bootstrapContext, _ := samplerExportContext(t)
	if err := samplerExportResult(t, startSamplerExport(bootstrapContext, fixture, session)); err != nil {
		t.Fatalf("bootstrap export: %v", err)
	}
	checkpoint := uint64(16)
	assertSamplerExportCheckpoint(t, fixture, session, &checkpoint)
	if err := fixture.source.ChangeModels(t.Context(), session, 16, "test-model-latest"); err != nil {
		t.Fatal(err)
	}

	firstContext, _ := samplerExportContext(t)
	firstDone := startSamplerExport(firstContext, fixture, session)
	waitSamplerExportSignal(t, first.incomingHeld, "the old export's first entry after the bootstrap cursor")
	peerContext, cancelPeer := samplerExportContext(t)
	// End the peer's first page at 36, ahead of the first exporter's 17–32 page.
	peerPaging := samplerTestPaging
	peerPaging.PageEntries = 20
	peerDone := startSamplerExportWithPaging(peerContext, fixture, session, peerPaging)
	waitSamplerExportSignal(t, peer.ackHeld, "the peer's committed cursor 36")
	if got := committedCursor(t, fixture.history, session); got != 36 {
		t.Fatalf("peer committed through %d while its acknowledgement was gated, want 36", got)
	}
	cancelPeer()
	if err := samplerExportResult(t, peerDone); status.Code(err) != codes.Canceled {
		t.Fatalf("interrupted peer export error = %v, want Canceled", err)
	}
	assertSamplerExportCheckpoint(t, fixture, session, &checkpoint)

	first.releaseIncoming()
	if err := samplerExportResult(t, firstDone); err != nil {
		t.Fatalf("export continuing after cumulative cursor 36: %v", err)
	}
	cursor := assertSamplerHistoryMatchesSource(t, fixture, session, "test-model-latest")
	if cursor != 48 || first.entriesReceived() != 32 {
		t.Fatalf("source cursor=%d, old stream sent %d entries; want 48 and two consecutive 16-entry pages", cursor, first.entriesReceived())
	}
	assertSamplerExportCheckpoint(t, fixture, session, &cursor)
	assertSamplerPending(t, fixture, session, false)
}

func TestSamplerExportRequiresCleanFinalStatusAndRetriesAfterAllEventsWereCommitted(t *testing.T) {
	failed := newSamplerExportPlan(0, 0, true)
	retry := newSamplerExportPlan(0, 0, false)
	fixture := newSamplerExportFixture(t, failed, retry)
	session := fixture.openSession(t)
	if err := fixture.source.ChangeModels(t.Context(), session, 2, "test-model-final"); err != nil {
		t.Fatal(err)
	}

	failedContext, _ := samplerExportContext(t)
	err := samplerExportResult(t, startSamplerExport(failedContext, fixture, session))
	if status.Code(err) != codes.Unavailable {
		t.Fatalf("export after the server's accepted snapshot returned %v, want Unavailable", err)
	}
	cursor := assertSamplerHistoryMatchesSource(t, fixture, session, "test-model-final")
	failed.mu.Lock()
	entries, batches := failed.entries, failed.batches
	failed.mu.Unlock()
	if entries != int(cursor) || batches != 1 {
		t.Fatalf("received %d entries in %d batches, want %d entries in one batch", entries, batches, cursor)
	}
	assertSamplerExportCheckpoint(t, fixture, session, nil)
	assertSamplerPending(t, fixture, session, true)

	retryContext, _ := samplerExportContext(t)
	if err := samplerExportResult(t, startSamplerExport(retryContext, fixture, session)); err != nil {
		t.Fatalf("retry after all event data was committed: %v", err)
	}
	if retry.entriesReceived() != 0 {
		t.Fatalf("retry resent %d committed events, want metadata-only reconciliation", retry.entriesReceived())
	}
	assertSamplerExportCheckpoint(t, fixture, session, &cursor)
	assertSamplerPending(t, fixture, session, false)
}

func TestCancelingOneSamplerExporterDoesNotStopItsPeer(t *testing.T) {
	canceled := newSamplerExportPlan(0, 0, false)
	canceled.holdInitialAck = true
	peer := newSamplerExportPlan(16, 0, false)
	fixture := newSamplerExportFixture(t, canceled, peer)
	defer canceled.releaseAcknowledgement()
	session := fixture.openSession(t)
	if err := fixture.source.ChangeModels(t.Context(), session, 9, "test-model-final"); err != nil {
		t.Fatal(err)
	}

	canceledContext, cancelCanceled := samplerExportContext(t)
	canceledDone := startSamplerExport(canceledContext, fixture, session)
	waitSamplerExportSignal(t, canceled.ackHeld, "the canceled export's initial History acknowledgement")
	peerContext, _ := samplerExportContext(t)
	peerDone := startSamplerExport(peerContext, fixture, session)
	waitSamplerExportSignal(t, peer.ackHeld, "the peer's committed first page")
	cancelCanceled()
	if err := samplerExportResult(t, canceledDone); status.Code(err) != codes.Canceled {
		t.Fatalf("canceled export error = %v, want Canceled", err)
	}
	peer.releaseAcknowledgement()
	if err := samplerExportResult(t, peerDone); err != nil {
		t.Fatalf("peer export after the other exporter was canceled: %v", err)
	}
	cursor := assertSamplerHistoryMatchesSource(t, fixture, session, "test-model-final")
	if cursor != 20 {
		t.Fatalf("source cursor %d, want 20", cursor)
	}
	assertSamplerExportCheckpoint(t, fixture, session, &cursor)
	assertSamplerPending(t, fixture, session, false)
}

func committedCursor(t *testing.T, history *storage.Store, sessionID string) uint64 {
	t.Helper()
	id, err := uuid.Parse(sessionID)
	if err != nil {
		t.Fatal(err)
	}
	page, err := history.ReadPage(t.Context(), id, 0, 1000)
	if err != nil {
		t.Fatal(err)
	}
	return page.GetLastCursor()
}
