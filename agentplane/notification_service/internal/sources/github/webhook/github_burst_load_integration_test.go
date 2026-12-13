package webhook

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"runtime"
	"sort"
	"testing"
	"time"

	mailboxtesting "github.com/agentydragon/ducktape/agentplane/notification_service/internal/mailbox/testing"
	"github.com/agentydragon/ducktape/agentplane/notification_service/internal/sourceadapter"
	githubmodel "github.com/agentydragon/ducktape/agentplane/notification_service/internal/sources/github/model"
	"github.com/agentydragon/ducktape/agentplane/notification_service/internal/sources/github/publication"
	"github.com/agentydragon/ducktape/agentplane/notification_service/internal/sources/github/publication/fanout"
	"github.com/agentydragon/ducktape/agentplane/notification_service/internal/sources/github/settings"
	githubstate "github.com/agentydragon/ducktape/agentplane/notification_service/internal/sources/github/state"
	"github.com/agentydragon/ducktape/agentplane/notification_service/internal/subscriptionstore"
	"github.com/agentydragon/ducktape/agentplane/notification_service/internal/transaction"
	"github.com/agentydragon/ducktape/agentplane/notification_service/internal/wakeup"
	"github.com/agentydragon/ducktape/agentplane/notification_service/model"
	"github.com/agentydragon/ducktape/agentplane/testing/eventually"
	"github.com/agentydragon/ducktape/agentplane/testing/listenertest"
	"github.com/agentydragon/ducktape/agentplane/testing/metrics"
	"github.com/agentydragon/ducktape/agentplane/testing/postgres"
	testwakeups "github.com/agentydragon/ducktape/agentplane/testing/wakeups"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	healthpb "google.golang.org/grpc/health/grpc_health_v1"
	"google.golang.org/grpc/status"
)

const (
	burstLoadApp            = int64(74221)
	burstLoadInstallation   = int64(74222)
	burstLoadRepository     = int64(74223)
	burstLoadForkInstall    = int64(74224)
	burstLoadForkRepo       = int64(74225)
	burstLoadFollowers      = 100
	burstLoadInertPRs       = 12_500
	burstLoadReceipts       = 500_000
	burstLoadBaseSHA        = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	burstLoadForkSHA        = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	burstLoadNoiseSHA       = "cccccccccccccccccccccccccccccccccccccccc"
	burstLoadNextSHA        = "dddddddddddddddddddddddddddddddddddddddd"
	burstLoadRepositoryName = "load-test-owner/load-test-repo"
	burstLoadForkName       = "load-test-fork/load-test-repo"
)

var (
	burstAsync       = flag.Bool("async_receipts", true, "Queue GitHub receipts for the publication worker")
	burstRequests    = flag.Int("requests", 80, "Number of signed CI webhooks in the burst")
	burstInterval    = flag.Duration("interval", 25*time.Millisecond, "Time between scheduled CI requests")
	burstWakeMode    = flag.String("wake_mode", "shadow", "GitHub subscription scheduling mode (app, shadow, targeted)")
	burstConcurrency = flag.Int("webhook_concurrency", 8, "Maximum active webhook handlers during the replay")
	burstQueueSize   = flag.Int("webhook_queue_size", 16, "Maximum webhook requests waiting for admission")
	burstTimeoutMS   = flag.Int("webhook_timeout_ms", settings.DefaultSettings().WebhookTimeoutMS, "Webhook request timeout in milliseconds")
	burstQueueWaitMS = flag.Int("webhook_queue_wait_ms", 500, "Admission wait budget in milliseconds")
)

type burstLoadTarget struct {
	db          *sql.DB
	runner      *transaction.Runner
	store       *subscriptionstore.Store
	coordinator *fanout.Coordinator
	state       *githubstate.State
	url         string
	owner       subscriptionstore.Owner
	source      githubmodel.Source
	baseAccess  githubstate.AccessKey
	forkAccess  githubstate.AccessKey
	baseFence   githubstate.AccessFence
	forkFence   githubstate.AccessFence
	baseRepo    githubmodel.Repository
	forkRepo    githubmodel.Repository
	subject     githubstate.SubjectKey
	mailbox     *mailboxtesting.Fake
	queue       func() burstQueue
	health      healthpb.HealthClient
}

type burstRequestResult struct {
	kind    string
	started time.Time
	latency time.Duration
	status  int
	detail  string
	err     error
}

type burstDrainResult struct {
	claims, pages, matched int
	started, finished      time.Time
	dueBefore, dueAfter    int
}

type burstHealthResult struct {
	status  healthpb.HealthCheckResponse_ServingStatus
	latency time.Duration
	err     error
}

type burstLoadHealthServer struct {
	healthpb.UnimplementedHealthServer
	db *sql.DB
}

func (s burstLoadHealthServer) Check(ctx context.Context, _ *healthpb.HealthCheckRequest) (*healthpb.HealthCheckResponse, error) {
	pingContext, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	if err := s.db.PingContext(pingContext); err != nil {
		return nil, status.Error(codes.Unavailable, "database ping failed")
	}
	return &healthpb.HealthCheckResponse{Status: healthpb.HealthCheckResponse_SERVING}, nil
}

func newBurstLoadTarget(t *testing.T) burstLoadTarget {
	t.Helper()
	dsn := integrationDatabase.Clone(t)
	db := postgres.Open(t, dsn)
	db.SetMaxOpenConns(16)
	db.SetMaxIdleConns(8)
	runner := transaction.New(db)
	store := subscriptionstore.New(db, runner, subscriptionstore.Quotas{
		SessionsPerAccount: burstLoadFollowers + 1, ActiveSubscriptionsPerSession: 1,
	})
	mailbox := &mailboxtesting.Fake{}
	serviceSettings := testSettings()
	serviceSettings.AppID = burstLoadApp
	serviceSettings.WakeMode = *burstWakeMode
	serviceSettings.AsyncReceipts = *burstAsync
	serviceSettings.WebhookConcurrency = *burstConcurrency
	serviceSettings.WebhookQueueSize = *burstQueueSize
	serviceSettings.WebhookQueueWaitMS = *burstQueueWaitMS
	serviceSettings.WebhookTimeoutMS = *burstTimeoutMS
	if err := serviceSettings.Validate(); err != nil {
		t.Fatal(err)
	}
	publisher := publication.Adapter{Mode: serviceSettings.WakeMode}
	coordinator := fanout.New(db, runner, store, mailbox, publisher)
	t.Logf("async_receipts=%t wake_mode=%s webhook_concurrency=%d webhook_queue_size=%d webhook_queue_wait_ms=%d webhook_timeout_ms=%d",
		serviceSettings.AsyncReceipts, serviceSettings.WakeMode, serviceSettings.WebhookConcurrency, serviceSettings.WebhookQueueSize, serviceSettings.WebhookQueueWaitMS, serviceSettings.WebhookTimeoutMS)
	handler := New(serviceSettings, settings.DefaultRetention(), coordinator)
	url := serve(t, handler)
	health := serveBurstLoadHealth(t, db)
	target := burstLoadTarget{
		db: db, runner: runner, store: store, coordinator: coordinator, mailbox: mailbox,
		queue: startReceiptWorker(t, dsn, coordinator),
		state: githubstate.New(db, runner, 10*time.Minute, publisher), url: url,
		owner:      subscriptionstore.Owner{Identity: model.Identity{Name: "burst-load", UID: "burst-load-identity"}},
		health:     health,
		baseRepo:   githubmodel.Repository{ID: burstLoadRepository, Name: burstLoadRepositoryName},
		forkRepo:   githubmodel.Repository{ID: burstLoadForkRepo, Name: burstLoadForkName},
		baseAccess: githubstate.AccessKey{AppID: burstLoadApp, InstallationID: burstLoadInstallation, RepositoryID: burstLoadRepository},
		forkAccess: githubstate.AccessKey{AppID: burstLoadApp, InstallationID: burstLoadForkInstall, RepositoryID: burstLoadForkRepo},
		subject:    githubstate.SubjectKey{RepositoryID: burstLoadRepository, Kind: "pull_request", Key: "7"},
		source: githubmodel.Source{
			Repository: burstLoadRepositoryName,
			Subject:    githubmodel.PullRequestSubject{Number: 7},
			Events:     []githubmodel.EventFilter{{Event: githubmodel.EventCheckRun, Actions: []string{"completed"}}},
		},
	}
	target.seed(t)
	return target
}

type burstQueue struct {
	pending, enqueued, applied, failures int64
}

// Mirror the running service, including its startup drain and PostgreSQL notifications.
func startReceiptWorker(t *testing.T, dsn string, c *fanout.Coordinator) func() burstQueue {
	t.Helper()
	provider, reader := metrics.New(t)
	registration, err := c.RegisterReceiptMetrics(provider.Meter("replay"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = registration.Unregister() })
	signals := testwakeups.ListenWakeups(t, dsn, wakeup.GitHubReceiptChannel)
	done := make(chan error, 1)
	go func() { done <- c.RunReceipts(t.Context(), signals[wakeup.GitHubReceiptChannel]) }()
	t.Cleanup(func() {
		if err := <-done; err != nil {
			t.Error(err)
		}
	})
	return func() burstQueue {
		t.Helper()
		const prefix = "agentplane_notifications_github_receipt_queue_"
		sample := metrics.Collect(t, reader)
		counter := func(name string) int64 {
			sum, ok := sample[prefix+name+"_total"].Data.(metricdata.Sum[int64])
			if !ok || len(sum.DataPoints) != 1 {
				t.Fatalf("expected one queue counter for %s", name)
			}
			return sum.DataPoints[0].Value
		}
		depth, ok := sample[prefix+"depth"].Data.(metricdata.Gauge[int64])
		if !ok || len(depth.DataPoints) != 1 {
			t.Fatal("missing receipt queue depth")
		}
		return burstQueue{
			pending:  depth.DataPoints[0].Value,
			enqueued: counter("enqueued"), applied: counter("applied"), failures: counter("failures"),
		}
	}
}

// A 202 only confirms storage. Wait after the last response at each boundary so no
// receipt can still change the scheduling or matching assertions for that phase.
func (l burstLoadTarget) awaitPublication(t *testing.T, accepted int) {
	t.Helper()
	want := int64(0)
	if *burstAsync {
		want = int64(accepted)
	}
	started := time.Now()
	first := l.queue()
	if first.enqueued != want {
		t.Fatalf("queue after HTTP = %+v, want %d enqueues", first, want)
	}
	last := first
	if first.pending != 0 || first.applied != want {
		eventually.Eventually(t, "all accepted GitHub receipts to publish", func() bool {
			last = l.queue()
			return last.pending == 0 && last.applied == want
		}, func() string { return fmt.Sprintf("queue = %+v, want %d applications", last, want) })
	}
	if last.failures != 0 {
		t.Fatalf("receipt worker failed during replay: %+v", last)
	}
	t.Logf("publication pending_after_http=%d drain_wait=%s enqueued=%d applied=%d failures=%d",
		first.pending, time.Since(started), last.enqueued, last.applied, last.failures)
}

func serveBurstLoadHealth(t *testing.T, db *sql.DB) healthpb.HealthClient {
	t.Helper()
	listener := listenertest.Loopback(t)
	server := grpc.NewServer()
	healthpb.RegisterHealthServer(server, burstLoadHealthServer{db: db})
	go func() {
		if err := server.Serve(listener); err != nil && err != grpc.ErrServerStopped {
			t.Errorf("serve health check: %v", err)
		}
	}()
	t.Cleanup(server.Stop)
	dialContext, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	connection, err := grpc.DialContext(dialContext, listener.Addr().String(),
		grpc.WithTransportCredentials(insecure.NewCredentials()), grpc.WithBlock())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = connection.Close() })
	return healthpb.NewHealthClient(connection)
}

func (l *burstLoadTarget) seed(t *testing.T) {
	t.Helper()
	ctx := t.Context()
	for _, grant := range []struct {
		key  githubstate.AccessKey
		name string
	}{{l.baseAccess, l.baseRepo.Name}, {l.forkAccess, l.forkRepo.Name}} {
		if err := l.state.Grant(ctx, grant.key, grant.name); err != nil {
			t.Fatal(err)
		}
	}
	var err error
	if l.baseFence, err = l.validateAccess(ctx, l.baseAccess, l.baseRepo.Name); err != nil {
		t.Fatal(err)
	}
	if l.forkFence, err = l.validateAccess(ctx, l.forkAccess, l.forkRepo.Name); err != nil {
		t.Fatal(err)
	}
	if _, err := l.db.ExecContext(ctx, `INSERT INTO github_subject (repository_id, kind, subject_key, generation)
		SELECT $1, 'pull_request', (10000 + n)::text, 0 FROM generate_series(1, $2) AS n
		ON CONFLICT DO NOTHING`, burstLoadRepository, burstLoadInertPRs); err != nil {
		t.Fatal(err)
	}
	if _, err := l.db.ExecContext(ctx, `INSERT INTO github_subject (repository_id, kind, subject_key, generation)
		VALUES ($1, 'pull_request', '7', 0) ON CONFLICT DO NOTHING`, burstLoadRepository); err != nil {
		t.Fatal(err)
	}
	if err := l.runner.Run(ctx, func(tx transaction.Tx) error {
		_, err := githubstate.AddRevisionsTx(ctx, tx, l.subject, []githubmodel.HeadRevision{{Repository: l.baseRepo, SHA: burstLoadBaseSHA}})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	seeded := time.Now()
	if _, err := l.db.ExecContext(ctx, `
		INSERT INTO github_delivery
			(app_id, delivery_id, installation_id, repository_id, event, action, head_sha, digest, payload, fact)
		SELECT $1, md5(n::text)::uuid, $2, $3, 'check_run', 'completed', $4,
			decode(md5('receipt-' || n::text), 'hex'), '{}'::jsonb, '{"noise":true}'::jsonb
		FROM generate_series(1, $5) AS n`,
		burstLoadApp, burstLoadInstallation, burstLoadRepository, burstLoadNoiseSHA, burstLoadReceipts); err != nil {
		t.Fatal(err)
	}
	if _, err := l.db.ExecContext(ctx, `ANALYZE github_delivery; ANALYZE github_subject`); err != nil {
		t.Fatal(err)
	}
	t.Logf("seeded %d inert receipts and %d empty pull-request subjects in %s",
		burstLoadReceipts, burstLoadInertPRs, time.Since(seeded))

	for i := range burstLoadFollowers {
		_, err := l.store.Subscribe(ctx, l.owner, sourceadapter.Subscribe{
			SessionID: fmt.Sprintf("burst-load-session-%03d", i), IdempotencyKey: "burst-load-follower",
			Source: sourceadapter.WrapGitHubSource(l.source), LifetimeDays: 7,
		}, sourceadapter.GitHubAuthorization{Access: l.baseAccess})
		if err != nil {
			t.Fatalf("create follower %d: %v", i, err)
		}
	}
}

func (l burstLoadTarget) validateAccess(ctx context.Context, key githubstate.AccessKey, repositoryName string) (githubstate.AccessFence, error) {
	lease, err := l.state.Acquire(ctx, key)
	if err != nil {
		return githubstate.AccessFence{}, err
	}
	if lease != nil {
		if err := l.state.CompleteAccess(ctx, *lease, &repositoryName); err != nil {
			return githubstate.AccessFence{}, err
		}
	}
	return l.state.Fence(ctx, key)
}

func (l burstLoadTarget) drain(t *testing.T) burstDrainResult {
	t.Helper()
	ctx := t.Context()
	result := burstDrainResult{started: time.Now()}
	if err := l.db.QueryRowContext(ctx, `SELECT count(*) FROM subscription
		WHERE github_app_id = $1 AND NOT cancelled AND next_attempt <= now()`, burstLoadApp).Scan(&result.dueBefore); err != nil {
		t.Fatal(err)
	}
	for {
		claim, err := l.store.ClaimSource(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if claim == nil {
			break
		}
		result.claims++
		var version, generation int64
		if err := l.db.QueryRowContext(ctx, `SELECT version, generation FROM subscription WHERE id = $1`, claim.SubscriptionID).
			Scan(&version, &generation); err != nil {
			t.Fatal(err)
		}
		var subjectGeneration int64
		if err := l.db.QueryRowContext(ctx, `SELECT generation FROM github_subject
			WHERE repository_id = $1 AND kind = 'pull_request' AND subject_key = '7'`, burstLoadRepository).
			Scan(&subjectGeneration); err != nil {
			t.Fatal(err)
		}
		baseUntil, err := l.state.ValidUntil(ctx, l.baseAccess)
		if err != nil {
			t.Fatal(err)
		}
		forkUntil, err := l.state.ValidUntil(ctx, l.forkAccess)
		if err != nil {
			t.Fatal(err)
		}
		repairAt := baseUntil
		if forkUntil.Before(repairAt) {
			repairAt = forkUntil
		}
		fences := []githubstate.AccessFence{l.baseFence, l.forkFence}
		matched, err := l.coordinator.Deliveries(ctx, fanout.Match{
			SubscriptionID: claim.SubscriptionID, AppID: burstLoadApp, Subject: l.subject,
			Filters: l.source.Filters(), Observations: l.source.CommitObservationSelection(), Fences: fences,
		})
		if err != nil {
			t.Fatal(err)
		}
		result.pages++
		result.matched += len(matched)
		recording := fanout.Recording{
			SubscriptionID: claim.SubscriptionID, Version: version, Generation: generation,
			Matched: matched, More: len(matched) == fanout.DeliveryPageSize,
			Fences: fences, Subject: l.subject, SubjectGeneration: subjectGeneration, RepairAt: repairAt,
		}
		if err := l.coordinator.Record(ctx, *claim, recording); err != nil {
			t.Fatalf("record follower %s: %v", claim.SubscriptionID, err)
		}
		if err := l.store.ReleaseSource(ctx, *claim); err != nil {
			t.Fatalf("release follower %s: %v", claim.SubscriptionID, err)
		}
	}
	if err := l.db.QueryRowContext(ctx, `SELECT count(*) FROM subscription
		WHERE github_app_id = $1 AND NOT cancelled AND next_attempt <= now()`, burstLoadApp).Scan(&result.dueAfter); err != nil {
		t.Fatal(err)
	}
	result.finished = time.Now()
	return result
}

func (l burstLoadTarget) checkRun(eventID int, repo githubmodel.Repository, installation int64, sha string) delivery {
	body := []byte(fmt.Sprintf(`{"action":"completed","installation":{"id":%d},"repository":{"id":%d,"full_name":%q},"check_run":{"id":%d,"head_sha":%q,"name":"load-check","status":"completed","conclusion":"success","app":{"id":812,"slug":"synthetic-ci","name":"Synthetic CI"}}}`,
		installation, repo.ID, repo.Name, eventID, sha))
	return signedDelivery("check_run", body)
}

func (l burstLoadTarget) lateForkAssociation() delivery {
	body := []byte(fmt.Sprintf(`{"action":"synchronize","installation":{"id":%d},"repository":{"id":%d,"full_name":%q},"pull_request":{"number":7,"head":{"sha":%q,"ref":"feature/load","repo":{"id":%d,"full_name":%q}},"base":{"ref":"devel","sha":%q}}}`,
		burstLoadInstallation, l.baseRepo.ID, l.baseRepo.Name, burstLoadForkSHA, l.forkRepo.ID, l.forkRepo.Name, burstLoadBaseSHA))
	return signedDelivery("pull_request", body)
}

func (l burstLoadTarget) branchMove() delivery {
	body := []byte(fmt.Sprintf(`{"installation":{"id":%d},"repository":{"id":%d,"full_name":%q},"ref":"refs/heads/devel","before":%q,"after":%q,"created":false,"deleted":false}`,
		burstLoadInstallation, l.baseRepo.ID, l.baseRepo.Name, burstLoadBaseSHA, burstLoadNextSHA))
	return signedDelivery("push", body)
}

func postBurstRequest(ctx context.Context, client *http.Client, url, kind string, request delivery) burstRequestResult {
	started := time.Now()
	httpRequest, err := deliveryRequest(ctx, request, url)
	if err != nil {
		return burstRequestResult{kind: kind, started: started, err: err}
	}
	response, err := client.Do(httpRequest)
	if err != nil {
		return burstRequestResult{kind: kind, started: started, latency: time.Since(started), err: err}
	}
	defer response.Body.Close()
	body, err := io.ReadAll(response.Body)
	result := burstRequestResult{kind: kind, started: started, latency: time.Since(started), status: response.StatusCode, err: err}
	if response.StatusCode != http.StatusAccepted {
		var refused refusal
		if err := json.Unmarshal(body, &refused); err == nil {
			result.detail = refused.Detail
		}
	}
	return result
}

func deliveryRequest(ctx context.Context, d delivery, url string) (*http.Request, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(d.body))
	if err != nil {
		return nil, err
	}
	request.Header.Set("X-GitHub-Event", d.event)
	request.Header.Set("X-GitHub-Delivery", d.id)
	request.Header.Set("X-Hub-Signature-256", d.signature)
	request.Header.Set("Content-Type", "application/json")
	return request, nil
}

func requireAcceptedLoadReceipt(t *testing.T, result burstRequestResult, label string) {
	t.Helper()
	if result.err != nil {
		t.Fatalf("%s HTTP request: %v", label, result.err)
	}
	if result.status != http.StatusAccepted {
		t.Fatalf("%s HTTP status = %d (%s), want 202", label, result.status, result.detail)
	}
}

func percentile(durations []time.Duration, percentile int) time.Duration {
	if len(durations) == 0 {
		return 0
	}
	ordered := append([]time.Duration(nil), durations...)
	sort.Slice(ordered, func(i, j int) bool { return ordered[i] < ordered[j] })
	index := (percentile*len(ordered)+99)/100 - 1
	if index < 0 {
		index = 0
	}
	return ordered[index]
}

func TestGitHubWebhookBurstReplay(t *testing.T) {
	requests, interval := *burstRequests, *burstInterval
	if requests <= 0 || interval <= 0 {
		t.Fatal("requests and interval must be positive")
	}
	l := newBurstLoadTarget(t)
	initial := l.drain(t)
	if initial.dueAfter != 0 || initial.claims != burstLoadFollowers {
		t.Fatalf("initial follower drain = %+v, want %d claims and no due work", initial, burstLoadFollowers)
	}
	client := &http.Client{Timeout: time.Duration(*burstTimeoutMS)*time.Millisecond + 20*time.Second}
	ctx := t.Context()
	lateResult := postBurstRequest(ctx, client, l.url, "late-check", l.checkRun(900001, l.forkRepo, burstLoadForkInstall, burstLoadForkSHA))
	requireAcceptedLoadReceipt(t, lateResult, "unassociated fork check")
	l.awaitPublication(t, 1)
	wantClaims := burstLoadFollowers
	if *burstWakeMode == "targeted" {
		wantClaims = 0
	}
	if got := l.drain(t); got.claims != wantClaims || got.matched != 0 || got.dueAfter != 0 {
		t.Fatalf("unassociated fork check drain = %+v, want %d claims, no match and no due work", got, wantClaims)
	}
	associationResult := postBurstRequest(ctx, client, l.url, "late-association", l.lateForkAssociation())
	requireAcceptedLoadReceipt(t, associationResult, "late fork association")
	l.awaitPublication(t, 2)
	associationDrain := l.drain(t)
	if associationDrain.matched != burstLoadFollowers || associationDrain.dueAfter != 0 {
		t.Fatalf("late fork association drain = %+v, want one match per follower and no due work", associationDrain)
	}
	t.Logf("late fork association accepted in %s; drain claims=%d matched=%d elapsed=%s due_after=%d",
		associationResult.latency, associationDrain.claims, associationDrain.matched,
		associationDrain.finished.Sub(associationDrain.started), associationDrain.dueAfter)

	branch := l.branchMove()
	started := time.Now()
	results := make(chan burstRequestResult, requests+1)
	healthResults := make(chan burstHealthResult, 1)
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for i := range requests {
		<-ticker.C
		request := l.checkRun(910000+i, l.baseRepo, burstLoadInstallation, burstLoadBaseSHA)
		go func() { results <- postBurstRequest(ctx, client, l.url, "check-run", request) }()
		if i == requests/2 {
			go func() { results <- postBurstRequest(ctx, client, l.url, "branch-move", branch) }()
			go func() {
				healthStarted := time.Now()
				healthContext, cancel := context.WithTimeout(ctx, 2*time.Second)
				defer cancel()
				response, err := l.health.Check(healthContext, &healthpb.HealthCheckRequest{})
				result := burstHealthResult{latency: time.Since(healthStarted), err: err}
				if response != nil {
					result.status = response.Status
				}
				healthResults <- result
			}()
		}
	}
	burstResults := make([]burstRequestResult, 0, requests+1)
	for range requests + 1 {
		burstResults = append(burstResults, <-results)
	}
	burstElapsed := time.Since(started)
	var acceptedLatencies []time.Duration
	var accepted, busy, unavailable, unexpected int
	var branchResult burstRequestResult
	for _, result := range burstResults {
		if result.kind == "branch-move" {
			branchResult = result
			continue
		}
		if result.status == http.StatusAccepted {
			accepted++
			if result.latency > 0 {
				acceptedLatencies = append(acceptedLatencies, result.latency)
			}
		} else if result.status == http.StatusServiceUnavailable && result.detail == "GitHub ingress busy" {
			busy++
		} else if result.status == http.StatusServiceUnavailable && result.detail == backendDown {
			unavailable++
		} else {
			unexpected++
		}
		if result.err != nil {
			t.Errorf("load request failed: %v", result.err)
		}
	}
	if branchResult.started.IsZero() {
		t.Fatal("branch move result was not received")
	}
	var branchRetry *burstRequestResult
	if branchResult.status != http.StatusAccepted || branchResult.err != nil {
		// The baseline can time out during invalidation. Reuse the receipt ID for a bounded retry so the
		// scenario still measures successful branch processing after the initial attempt has been recorded.
		retry := postBurstRequest(ctx, client, l.url, "branch-retry", branch)
		requireAcceptedLoadReceipt(t, retry, "branch move retry")
		branchRetry = &retry
	}
	healthResult := <-healthResults
	if healthResult.err != nil {
		t.Fatalf("gRPC health check during burst: %v", healthResult.err)
	}
	if healthResult.status != healthpb.HealthCheckResponse_SERVING {
		t.Fatalf("gRPC health status during burst = %s, want SERVING", healthResult.status)
	}
	if unexpected != 0 {
		t.Fatalf("%d CI burst requests had an unexpected HTTP status", unexpected)
	}
	// The two fork fixtures and one branch move each contribute one unique receipt.
	l.awaitPublication(t, accepted+3)
	drain := l.drain(t)
	if drain.matched != accepted*burstLoadFollowers || drain.dueAfter != 0 {
		t.Fatalf("burst drain = %+v, want %d accepted checks for %d followers and no due work",
			drain, accepted, burstLoadFollowers)
	}
	// Check each mailbox independently. Matching the aggregate alone could hide a missed follower.
	delivered := make(map[string]int)
	for _, entry := range l.mailbox.Entries() {
		delivered[entry.SessionID]++
	}
	for i := range burstLoadFollowers {
		session := fmt.Sprintf("burst-load-session-%03d", i)
		if got := delivered[session]; got != accepted+1 {
			t.Fatalf("mailbox %s has %d distinct entries, want the late fork check and %d burst checks", session, got, accepted)
		}
	}
	changedSubjects := postgres.Count(t, l.db, `SELECT count(*) FROM github_subject
		WHERE repository_id = $1 AND kind = 'pull_request' AND subject_key BETWEEN '10000' AND $2::text AND generation > 0`,
		burstLoadRepository, fmt.Sprint(10000+burstLoadInertPRs))
	dueCount, err := pendingLoadSubscriptions(ctx, l.db)
	if err != nil {
		t.Fatal(err)
	}
	if changedSubjects != 0 {
		t.Fatalf("branch move changed %d inert pull-request subjects", changedSubjects)
	}
	if dueCount != 0 {
		t.Fatalf("%d active subscriptions remain due after drain", dueCount)
	}
	var heap runtime.MemStats
	runtime.ReadMemStats(&heap)
	pool := l.db.Stats()
	t.Logf("post_burst_drain seeded receipts=%d inert_pr_subjects=%d followers=%d", burstLoadReceipts, burstLoadInertPRs, burstLoadFollowers)
	t.Logf("post_burst_drain burst requests=%d interval=%s elapsed=%s scheduled_rate=%.1f/s accepted=%d busy=%d unavailable=%d accepted_p50=%s accepted_p95=%s accepted_p99=%s",
		requests, interval, burstElapsed, 1/interval.Seconds(),
		accepted, busy, unavailable, percentile(acceptedLatencies, 50), percentile(acceptedLatencies, 95), percentile(acceptedLatencies, 99))
	t.Logf("post_burst_drain health_during_burst status=%s latency=%s db_pool open=%d in_use=%d idle=%d wait_count=%d wait_duration=%s heap_alloc=%d heap_sys=%d",
		healthResult.status, healthResult.latency, pool.OpenConnections, pool.InUse, pool.Idle, pool.WaitCount, pool.WaitDuration,
		heap.Alloc, heap.Sys)
	if branchRetry == nil {
		t.Logf("post_burst_drain branch_move original_status=%d original_detail=%q original_latency=%s retry=none changed_empty_pr_subjects=%d; drain claims=%d pages=%d matched=%d elapsed=%s due_after=%d",
			branchResult.status, branchResult.detail, branchResult.latency, changedSubjects,
			drain.claims, drain.pages, drain.matched, drain.finished.Sub(drain.started), drain.dueAfter)
	} else {
		t.Logf("post_burst_drain branch_move original_status=%d original_detail=%q original_error=%v original_latency=%s retry_status=%d retry_detail=%q retry_latency=%s changed_empty_pr_subjects=%d; drain claims=%d pages=%d matched=%d elapsed=%s due_after=%d",
			branchResult.status, branchResult.detail, branchResult.err, branchResult.latency,
			branchRetry.status, branchRetry.detail, branchRetry.latency, changedSubjects,
			drain.claims, drain.pages, drain.matched, drain.finished.Sub(drain.started), drain.dueAfter)
	}
}

func pendingLoadSubscriptions(ctx context.Context, db *sql.DB) (int, error) {
	var count int
	err := db.QueryRowContext(ctx, `SELECT count(*) FROM subscription
		WHERE github_app_id = $1 AND NOT cancelled AND next_attempt IS NOT NULL AND next_attempt <= now()`, burstLoadApp).Scan(&count)
	return count, err
}
