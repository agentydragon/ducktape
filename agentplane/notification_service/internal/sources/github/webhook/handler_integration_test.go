package webhook

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha1"
	"crypto/sha256"
	"crypto/sha512"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"hash"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/agentydragon/ducktape/agentplane/notification_service/internal/sources/github/publication"
	"github.com/agentydragon/ducktape/agentplane/notification_service/internal/sources/github/publication/fanout"

	mailboxtesting "github.com/agentydragon/ducktape/agentplane/notification_service/internal/mailbox/testing"
	githubstate "github.com/agentydragon/ducktape/agentplane/notification_service/internal/sources/github/state" // Distinguishes GitHub persistence from local state values.
	"github.com/agentydragon/ducktape/agentplane/notification_service/internal/subscriptionstore"
	"github.com/agentydragon/ducktape/agentplane/notification_service/internal/testlog"
	"github.com/agentydragon/ducktape/agentplane/notification_service/internal/transaction"
	"github.com/agentydragon/ducktape/agentplane/notification_service/internal/wakeup"
	"github.com/agentydragon/ducktape/agentplane/notification_service/notificationconfig"
	retentionpb "github.com/agentydragon/ducktape/agentplane/proto/retention"
	"github.com/agentydragon/ducktape/agentplane/testing/jsonassert"
	"github.com/agentydragon/ducktape/agentplane/testing/listenertest"
	"github.com/agentydragon/ducktape/agentplane/testing/postgres"
	testwakeups "github.com/agentydragon/ducktape/agentplane/testing/wakeups"
	"github.com/google/uuid"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/durationpb"
)

const (
	testSecret = "test-webhook-secret-0123456789"
	testAppID  = 4242
	// bodyLimit is the smallest max_body_bytes the settings allow.
	bodyLimit = 1024
)

func testSettings() *notificationconfig.GitHubApp {
	return &notificationconfig.GitHubApp{AppId: proto.Int32(testAppID), MaxBodyBytes: proto.Int32(bodyLimit)}
}

// discardPayloads sets a zero raw-body retention.
func discardPayloads(_ *notificationconfig.GitHubApp, retention *notificationconfig.GitHub) {
	retention.Retention = &notificationconfig.GitHubRetention{
		RawBodies: &retentionpb.Retention{Period: &retentionpb.Retention_Duration{Duration: durationpb.New(0)}},
	}
}

func openDatabase(t *testing.T, url string) *sql.DB {
	t.Helper()
	db := postgres.Open(t, url)
	return db
}

func newHandler(db *sql.DB, configure func(*notificationconfig.GitHubApp, *notificationconfig.GitHub)) *Handler {
	settings, retention := testSettings(), &notificationconfig.GitHub{}
	if configure != nil {
		configure(settings, retention)
	}
	runner := transaction.New(db)
	return New(settings, retention, testSecret, fanout.New(db, runner, subscriptionstore.New(db, runner, subscriptionstore.Quotas{SessionsPerAccount: 64, ActiveSubscriptionsPerSession: 64}), &mailboxtesting.Fake{}, publication.Adapter{}))
}

// serve is the URL of the route served over HTTP, as the facade serves it.
func serve(t *testing.T, handler http.Handler) string {
	t.Helper()
	mux := http.NewServeMux()
	mux.Handle(Pattern, handler)
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)
	return server.URL + "/v1/webhooks/github"
}

// route is a Handler over the shared database, served over HTTP.
type route struct {
	*Handler
	URL string
	db  *sql.DB
}

func newRoute(t *testing.T, configure func(*notificationconfig.GitHubApp, *notificationconfig.GitHub)) route {
	t.Helper()
	db := openDatabase(t, integrationDatabase.URL)
	handler := newHandler(db, configure)
	return route{Handler: handler, URL: serve(t, handler), db: db}
}

// delivery is a request to the route. Its fields are the header texts, so that a test can corrupt each.
type delivery struct {
	event     string
	id        string
	body      []byte
	signature string
}

func sign(body []byte) string {
	mac := hmac.New(sha256.New, []byte(testSecret))
	mac.Write(body)
	return "sha256=" + hex.EncodeToString(mac.Sum(nil))
}

func signedDelivery(event string, body []byte) delivery {
	return delivery{event: event, id: uuid.NewString(), body: body, signature: sign(body)}
}

func (d delivery) request(t *testing.T, url string, body io.Reader) *http.Request {
	t.Helper()
	request, err := http.NewRequestWithContext(t.Context(), http.MethodPost, url, body)
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("X-GitHub-Event", d.event)
	request.Header.Set("X-GitHub-Delivery", d.id)
	request.Header.Set("X-Hub-Signature-256", d.signature)
	request.Header.Set("Content-Type", "application/json")
	return request
}

type answer struct {
	status int
	header http.Header
	body   []byte
}

const (
	acceptedBody  = `{"accepted":true,"duplicate":false}`
	duplicateBody = `{"accepted":true,"duplicate":true}`
)

func (a answer) expect(t *testing.T, status int, want string) {
	t.Helper()
	if a.status != status {
		t.Fatalf("status %d, want %d: %s", a.status, status, a.body)
	}
	if contentType := a.header.Get("Content-Type"); contentType != "application/json" {
		t.Errorf("Content-Type %q", contentType)
	}
	jsonassert.RequireEqual(t, a.body, []byte(want))
}

func (a answer) expectRefusal(t *testing.T, status int, detail string) {
	t.Helper()
	body, err := json.Marshal(map[string]string{"detail": detail})
	if err != nil {
		t.Fatal(err)
	}
	a.expect(t, status, string(body))
}

func send(request *http.Request) (answer, error) {
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		return answer{}, err
	}
	defer response.Body.Close()
	body, err := io.ReadAll(response.Body)
	return answer{status: response.StatusCode, header: response.Header, body: body}, err
}

func (d delivery) post(t *testing.T, url string) answer {
	t.Helper()
	result, err := send(d.request(t, url, bytes.NewReader(d.body)))
	if err != nil {
		t.Fatal(err)
	}
	return result
}

// stored is how many deliveries of this ID the database holds.
func (r route) stored(t *testing.T, id string) int {
	t.Helper()
	var count int
	if err := r.db.QueryRowContext(t.Context(),
		`SELECT count(*) FROM github_delivery WHERE app_id = $1 AND delivery_id = $2`, testAppID, id).Scan(&count); err != nil {
		t.Fatal(err)
	}
	return count
}

func (r route) storedPayload(t *testing.T, id string) []byte {
	t.Helper()
	var payload []byte
	if err := r.db.QueryRowContext(t.Context(),
		`SELECT payload FROM github_delivery WHERE app_id = $1 AND delivery_id = $2`, testAppID, id).Scan(&payload); err != nil {
		t.Fatal(err)
	}
	return payload
}

func issueComment(number int, comment string) []byte {
	return fmt.Appendf(nil,
		`{"action":"created","installation":{"id":11},"repository":{"id":100,"full_name":"owner/repo"},"issue":{"number":%d},"comment":{"body":%q}}`,
		number, comment)
}

// issueCommentOfSize is an issue_comment body of exactly size bytes.
func issueCommentOfSize(t *testing.T, size int) []byte {
	t.Helper()
	empty := issueComment(7, "")
	if len(empty) > size {
		t.Fatalf("an issue_comment body is at least %d bytes", len(empty))
	}
	return issueComment(7, strings.Repeat("x", size-len(empty)))
}

func TestAcceptedDeliveryIsStoredOnceAndRedeliveredAsDuplicate(t *testing.T) {
	r := newRoute(t, nil)
	d := signedDelivery("issue_comment", issueComment(7, "hello"))

	d.post(t, r.URL).expect(t, http.StatusAccepted, acceptedBody)
	jsonassert.SameValue(t, r.storedPayload(t, d.id), d.body)

	d.post(t, r.URL).expect(t, http.StatusAccepted, duplicateBody)
	if count := r.stored(t, d.id); count != 1 {
		t.Errorf("%d deliveries stored", count)
	}
}

func TestZeroPayloadRetentionStoresOnlyTheFactAndStillDeduplicates(t *testing.T) {
	r := newRoute(t, discardPayloads)
	d := signedDelivery("issue_comment", issueComment(7, "comment content"))
	d.post(t, r.URL).expect(t, http.StatusAccepted, acceptedBody)

	var bodyIsNull bool
	var fact []byte
	if err := r.db.QueryRowContext(t.Context(), `
		SELECT payload IS NULL, fact FROM github_delivery WHERE app_id = $1 AND delivery_id = $2`,
		testAppID, d.id).Scan(&bodyIsNull, &fact); err != nil {
		t.Fatal(err)
	}
	if !bodyIsNull {
		t.Fatal("zero payload retention stored a raw webhook body")
	}
	var payload map[string]any
	if err := json.Unmarshal(fact, &payload); err != nil {
		t.Fatal(err)
	}
	comment := payload["comment"].(map[string]any)
	if comment["body"] != "comment content" {
		t.Fatalf("stored fact = %s, want comment content", fact)
	}
	d.post(t, r.URL).expect(t, http.StatusAccepted, duplicateBody)
	if count := r.stored(t, d.id); count != 1 {
		t.Fatalf("%d receipts stored after redelivery, want one", count)
	}
}

func TestInstallationEventWithoutRepositoryIsAccepted(t *testing.T) {
	r := newRoute(t, nil)
	d := signedDelivery("installation", []byte(`{"action":"created","installation":{"id":12}}`))

	d.post(t, r.URL).expect(t, http.StatusAccepted, acceptedBody)
	if count := r.stored(t, d.id); count != 1 {
		t.Errorf("%d deliveries stored", count)
	}
}

func TestRedeliveryWithOtherContentIsAConflict(t *testing.T) {
	r := newRoute(t, nil)
	first := signedDelivery("issue_comment", issueComment(7, "first"))
	first.post(t, r.URL).expect(t, http.StatusAccepted, acceptedBody)

	changed := signedDelivery("issue_comment", issueComment(7, "changed"))
	changed.id = first.id
	changed.post(t, r.URL).expectRefusal(t, http.StatusConflict, githubstate.ErrDeliveryReused.Error())
	jsonassert.SameValue(t, r.storedPayload(t, first.id), first.body)
}

func TestPingIsAcceptedUnparsedAndStoresNothing(t *testing.T) {
	r := newRoute(t, nil)
	// GitHub's ping carries a JSON body, but the route accepts what is signed without reading it.
	d := signedDelivery("ping", []byte("not JSON"))

	d.post(t, r.URL).expect(t, http.StatusAccepted, acceptedBody)
	if count := r.stored(t, d.id); count != 0 {
		t.Errorf("%d deliveries stored", count)
	}

	d.signature = "sha256=" + strings.Repeat("0", 64)
	d.post(t, r.URL).expectRefusal(t, http.StatusUnauthorized, "invalid GitHub signature")
}

// The example of GitHub's "Validating webhook deliveries" documentation, which the other tests' own signing cannot
// stand in for.
func TestSignatureIsTheHMACGitHubDocuments(t *testing.T) {
	handler := New(testSettings(), nil, "It's a Secret to Everybody", nil)

	if !handler.signed([]byte("Hello, World!"), "sha256=757107ea0eb2509fc211221cce984b8a37570b6d7586c22c46f4379c8b043e17") {
		t.Error("the documented signature was refused")
	}
}

func TestSignatureRejectsOtherGitHubAlgorithms(t *testing.T) {
	handler := New(testSettings(), nil, testSecret, nil)
	body := []byte("signed payload")
	for name, mac := range map[string]hash.Hash{
		"sha1":   hmac.New(sha1.New, []byte(testSecret)),
		"sha512": hmac.New(sha512.New, []byte(testSecret)),
	} {
		mac.Write(body)
		signature := name + "=" + hex.EncodeToString(mac.Sum(nil))
		if handler.signed(body, signature) {
			t.Errorf("accepted %s signature", name)
		}
	}
}

func TestSignatureMustBeTheBodysExactHMAC(t *testing.T) {
	r := newRoute(t, nil)
	valid := sign(issueComment(7, "signed"))
	for name, signature := range map[string]string{
		"missing":             "",
		"zeros":               "sha256=" + strings.Repeat("0", 64),
		"no algorithm prefix": strings.TrimPrefix(valid, "sha256="),
		"upper case":          "sha256=" + strings.ToUpper(strings.TrimPrefix(valid, "sha256=")),
		"another body's":      sign(issueComment(7, "another")),
		"not ASCII":           "sha256=é",
	} {
		t.Run(name, func(t *testing.T) {
			d := signedDelivery("issue_comment", issueComment(7, "signed"))
			d.signature = signature
			d.post(t, r.URL).expectRefusal(t, http.StatusUnauthorized, "invalid GitHub signature")
			if count := r.stored(t, d.id); count != 0 {
				t.Errorf("%d deliveries stored", count)
			}
		})
	}
}

func TestRefusedDeliveriesAreLoggedBoundedAndRedacted(t *testing.T) {
	const sentinel = "private-payload-sentinel"
	longEvent := strings.Repeat("x", 200)
	r := newRoute(t, nil)
	noRepository := []byte(`{"action":"created","installation":{"id":11},"issue":{"number":7}}`)
	badInstallation := []byte(fmt.Sprintf(`{"action":"created","installation":{"id":%q},"repository":{"id":100,"full_name":"owner/repo"}}`, sentinel))
	notJSON := []byte("{invalid " + sentinel)

	for _, c := range []struct {
		name    string
		event   string
		body    []byte
		corrupt func(*delivery)
		status  int
		detail  string
		reason  string
		hasID   bool
	}{
		{
			name: "delivery ID not a UUID", event: "issue_comment", body: issueComment(7, sentinel),
			corrupt: func(d *delivery) { d.id = sentinel + "-id" },
			status:  http.StatusBadRequest, detail: invalidDelivery, reason: "invalid_delivery_id",
		},
		{
			name: "delivery ID is checked before the signature", event: "issue_comment", body: issueComment(7, sentinel),
			corrupt: func(d *delivery) { d.id, d.signature = sentinel+"-id", "sha256=bad-signature-sentinel" },
			status:  http.StatusBadRequest, detail: invalidDelivery, reason: "invalid_delivery_id",
		},
		{
			name: "bad signature", event: "issue_comment", body: issueComment(7, sentinel),
			corrupt: func(d *delivery) { d.signature = "sha256=bad-signature-sentinel" },
			status:  http.StatusUnauthorized, detail: "invalid GitHub signature", reason: "invalid_signature", hasID: true,
		},
		{
			name: "unsupported event", event: "unknown_event", body: issueComment(7, sentinel),
			status: http.StatusBadRequest, detail: invalidDelivery, reason: "unsupported_event", hasID: true,
		},
		{
			name: "no event", event: "", body: issueComment(7, sentinel),
			status: http.StatusBadRequest, detail: invalidDelivery, reason: "unsupported_event", hasID: true,
		},
		{
			name: "event longer than the log bound", event: longEvent, body: issueComment(7, sentinel),
			status: http.StatusBadRequest, detail: invalidDelivery, reason: "unsupported_event", hasID: true,
		},
		{
			name: "the header, not the body, selects the event", event: "check_suite", body: issueComment(7, sentinel),
			status: http.StatusBadRequest, detail: invalidDelivery, reason: "payload_validation", hasID: true,
		},
		{
			name: "event about a repository without one", event: "issue_comment", body: noRepository,
			status: http.StatusBadRequest, detail: invalidDelivery, reason: "missing_repository", hasID: true,
		},
		{
			name: "field of the wrong type", event: "issue_comment", body: badInstallation,
			status: http.StatusBadRequest, detail: invalidDelivery, reason: "payload_validation", hasID: true,
		},
		{
			name: "not JSON", event: "issue_comment", body: notJSON,
			status: http.StatusBadRequest, detail: invalidDelivery, reason: "payload_validation", hasID: true,
		},
	} {
		t.Run(c.name, func(t *testing.T) {
			logs := testlog.Capture(t)
			d := signedDelivery(c.event, c.body)
			if c.corrupt != nil {
				c.corrupt(&d)
			}
			signed := d.signature
			d.post(t, r.URL).expectRefusal(t, c.status, c.detail)

			records := logs.Records(t, "msg", "GitHub webhook rejected")
			if len(records) != 1 {
				t.Fatalf("%d rejection records, want 1: %s", len(records), logs)
			}
			record := records[0]
			if record["status"] != float64(c.status) {
				t.Errorf("logged status %v, want %d", record["status"], c.status)
			}
			if record["reason"] != c.reason {
				t.Errorf("reason %v, want %s", record["reason"], c.reason)
			}
			wantEvent := c.event
			if len(wantEvent) > maxLoggedEvent {
				wantEvent = wantEvent[:maxLoggedEvent]
			}
			if record["event"] != wantEvent || record["event_truncated"] != (len(c.event) > maxLoggedEvent) {
				t.Errorf("event %v (truncated %v), want %q", record["event"], record["event_truncated"], wantEvent)
			}
			if _, has := record["delivery_id"]; has != c.hasID {
				t.Errorf("delivery_id logged = %v, want %v", has, c.hasID)
			}
			if c.hasID && record["delivery_id"] != d.id {
				t.Errorf("delivery_id %v, want %s", record["delivery_id"], d.id)
			}
			for _, secret := range []string{sentinel, testSecret, signed, string(c.body)} {
				if secret != "" && strings.Contains(logs.String(), secret) {
					t.Errorf("log carries %q: %s", secret, logs)
				}
			}
			if c.hasID {
				if count := r.stored(t, d.id); count != 0 {
					t.Errorf("%d deliveries stored", count)
				}
			}
		})
	}
}

func TestBodyLimitIsInclusiveAndCheckedBeforeTheSignature(t *testing.T) {
	logs := testlog.Capture(t)
	r := newRoute(t, nil)

	atLimit := signedDelivery("issue_comment", issueCommentOfSize(t, bodyLimit))
	atLimit.post(t, r.URL).expect(t, http.StatusAccepted, acceptedBody)

	over := signedDelivery("issue_comment", issueCommentOfSize(t, bodyLimit+1))
	over.signature = sign([]byte("a body that was not sent"))
	over.post(t, r.URL).expectRefusal(t, http.StatusRequestEntityTooLarge, "GitHub payload exceeds configured limit")
	records := logs.Records(t, "msg", "GitHub webhook rejected")
	if len(records) != 1 || records[0]["reason"] != "body_too_large" || records[0]["status"] != float64(http.StatusRequestEntityTooLarge) || records[0]["delivery_id"] != over.id {
		t.Fatalf("oversized webhook log: %v", records)
	}
	if strings.Contains(logs.String(), over.signature) || strings.Contains(logs.String(), string(over.body)) {
		t.Fatal("sensitive request data in rejection log")
	}
	if count := r.stored(t, over.id); count != 0 {
		t.Errorf("%d deliveries stored", count)
	}
}

// signalingBody reports the first read of a request body, which the handler makes once it holds a slot. Every request
// of a test shares the once, so only the first read signals.
type signalingBody struct {
	io.ReadCloser
	once    *sync.Once
	started chan struct{}
}

func (b *signalingBody) Read(p []byte) (int, error) {
	b.once.Do(func() { close(b.started) })
	return b.ReadCloser.Read(p)
}

type outcome struct {
	answer answer
	err    error
}

// postStreamed sends the delivery with a body the test finishes by hand, and delivers the answer on the channel.
func (d delivery) postStreamed(t *testing.T, url string) (*io.PipeWriter, <-chan outcome) {
	t.Helper()
	reader, writer := io.Pipe()
	t.Cleanup(func() { writer.Close() })
	answers := make(chan outcome, 1)
	request := d.request(t, url, reader)
	go func() {
		a, err := send(request)
		answers <- outcome{answer: a, err: err}
	}()
	return writer, answers
}

func TestAdmissionReclaimsQueueCapacity(t *testing.T) {
	for _, outcome := range []string{"admitted", "cancelled", "wait timeout", "overall timeout"} {
		t.Run(outcome, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				s := testSettings()
				s.WebhookConcurrency, s.WebhookQueueSize = proto.Int32(1), proto.Int32(1)
				h := New(s, nil, testSecret, nil)
				h.slots <- struct{}{}
				ctx, cancel := context.WithTimeout(t.Context(), h.bound)
				defer cancel()
				if outcome == "overall timeout" {
					var stop context.CancelFunc
					ctx, stop = context.WithTimeout(ctx, h.queueWait/2)
					defer stop()
				}
				result := make(chan string, 1)
				go func() { result <- h.admit(ctx) }()
				synctest.Wait()
				if len(h.waiting) != 1 || h.admit(t.Context()) != "ingress_busy" {
					t.Fatal("expected one waiter and immediate overflow")
				}
				want := "admission_timeout"
				switch outcome {
				case "admitted":
					<-h.slots
					want = ""
				case "cancelled":
					cancel()
					want = "admission_cancelled"
				}
				if got := <-result; got != want || len(h.waiting) != 0 || len(h.slots) != 1 {
					t.Fatalf("reason=%q, waiting=%d, active=%d", got, len(h.waiting), len(h.slots))
				}
			})
		})
	}
}

func TestQueueTimeoutDoesNotReadBody(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := testSettings()
		s.WebhookConcurrency, s.WebhookQueueSize = proto.Int32(1), proto.Int32(1)
		h := New(s, nil, testSecret, nil)
		h.slots <- struct{}{}
		r := httptest.NewRequest(http.MethodPost, "/v1/webhooks/github", strings.NewReader("body"))
		started := make(chan struct{})
		r.Body = &signalingBody{ReadCloser: r.Body, once: &sync.Once{}, started: started}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != http.StatusServiceUnavailable || w.Header().Get("Retry-After") != "5" {
			t.Fatalf("queue timeout: %d %v", w.Code, w.Header())
		}
		select {
		case <-started:
			t.Fatal("queued request read body")
		default:
		}
	})
}

func TestSaturatedReplicaRefusesInsteadOfQueueingAndFreesTheSlotAfterwards(t *testing.T) {
	db := openDatabase(t, integrationDatabase.URL)
	handler := newHandler(db, func(s *notificationconfig.GitHubApp, _ *notificationconfig.GitHub) {
		s.WebhookConcurrency = proto.Int32(1)
	})
	started := make(chan struct{})
	var once sync.Once
	url := serve(t, http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		request.Body = &signalingBody{ReadCloser: request.Body, once: &once, started: started}
		handler.ServeHTTP(w, request)
	}))
	r := route{Handler: handler, URL: url, db: db}

	holder := signedDelivery("issue_comment", issueComment(7, "holds the slot"))
	body, holderAnswer := holder.postStreamed(t, url)
	<-started

	// The holder is inside the handler, reading its body, so the one slot is taken.
	waiting := signedDelivery("issue_comment", issueComment(8, "refused"))
	busy := waiting.post(t, url)
	busy.expectRefusal(t, http.StatusServiceUnavailable, "GitHub ingress busy")
	if retry := busy.header.Get("Retry-After"); retry != "5" {
		t.Errorf("Retry-After %q", retry)
	}
	if count := r.stored(t, waiting.id); count != 0 {
		t.Errorf("%d refused deliveries stored", count)
	}

	if _, err := body.Write(holder.body); err != nil {
		t.Fatal(err)
	}
	body.Close()
	finished := <-holderAnswer
	if finished.err != nil {
		t.Fatal(finished.err)
	}
	finished.answer.expect(t, http.StatusAccepted, acceptedBody)

	waiting.post(t, url).expect(t, http.StatusAccepted, acceptedBody)
}

func TestBodyThatNeverFinishesIsCutOffAtTheBound(t *testing.T) {
	r := newRoute(t, nil)
	r.bound = 300 * time.Millisecond
	d := signedDelivery("issue_comment", issueComment(7, "slow"))

	body, answers := d.postStreamed(t, r.URL)
	go func() { _, _ = body.Write(d.body[:10]) }()
	result := <-answers
	if result.err != nil {
		t.Fatal(result.err)
	}
	result.answer.expectRefusal(t, http.StatusServiceUnavailable, backendDown)
	if count := r.stored(t, d.id); count != 0 {
		t.Errorf("%d deliveries stored", count)
	}
}

func TestCommitThatStallsIsCutOffAtTheBoundAndStoresNothing(t *testing.T) {
	r := newRoute(t, nil)
	r.bound = 2 * time.Second
	d := signedDelivery("issue_comment", issueComment(7, "stalled"))

	// A lock on the table the ingest reads first stalls it behind the transaction that holds it.
	blocker, err := r.db.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { blocker.Rollback() })
	if _, err := blocker.ExecContext(t.Context(), `LOCK TABLE github_delivery IN ACCESS EXCLUSIVE MODE`); err != nil {
		t.Fatal(err)
	}

	d.post(t, r.URL).expectRefusal(t, http.StatusServiceUnavailable, backendDown)
	if err := blocker.Rollback(); err != nil {
		t.Fatal(err)
	}
	if count := r.stored(t, d.id); count != 0 {
		t.Errorf("%d deliveries stored by the cut-off attempt", count)
	}
	d.post(t, r.URL).expect(t, http.StatusAccepted, acceptedBody)
}

func TestUnreachableDatabaseIsUnavailable(t *testing.T) {
	db := openDatabase(t, "postgres://postgres:postgres@"+listenertest.RefusingAddress(t)+"/postgres?sslmode=disable")
	url := serve(t, newHandler(db, nil))

	signedDelivery("issue_comment", issueComment(7, "nowhere")).post(t, url).
		expectRefusal(t, http.StatusServiceUnavailable, backendDown)
}

func TestNoFollowersDoNotNeedWorkerWakeups(t *testing.T) {
	r := newRoute(t, nil)
	observe := testwakeups.Observe(t, r.db, integrationDatabase.URL, wakeup.WorkChannel)
	wakes := func(d delivery, want string) bool {
		t.Helper()
		return observe(func() { d.post(t, r.URL).expect(t, http.StatusAccepted, want) })[wakeup.WorkChannel]
	}
	d := signedDelivery("issue_comment", issueComment(7, "wakes"))
	if wakes(d, acceptedBody) {
		t.Error("a delivery without followers woke workers")
	}
	if wakes(d, duplicateBody) {
		t.Error("a redelivery woke the workers")
	}
}

func TestReceiptDoesNotWaitForReconciliation(t *testing.T) {
	db := openDatabase(t, integrationDatabase.Clone(t))
	handler := newHandler(db, func(s *notificationconfig.GitHubApp, retention *notificationconfig.GitHub) {
		discardPayloads(s, retention)
		s.AsyncReceipts = proto.Bool(true)
	})
	url := serve(t, handler)
	d := signedDelivery("issue_comment", issueComment(7, "pending"))
	err := transaction.New(db).Run(t.Context(), func(tx transaction.Tx) error {
		if err := githubstate.Lock(t.Context(), tx); err != nil {
			return err
		}
		d.post(t, url).expect(t, http.StatusAccepted, acceptedBody)
		d.post(t, url).expect(t, http.StatusAccepted, duplicateBody)
		changed := signedDelivery("issue_comment", issueComment(7, "changed"))
		changed.id = d.id
		changed.post(t, url).expectRefusal(t, http.StatusConflict, githubstate.ErrDeliveryReused.Error())
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if postgres.Count(t, db, `SELECT count(*) FROM github_delivery_work w JOIN github_delivery d ON d.position=w.delivery_position WHERE payload IS NULL AND delivery_id=$1`, d.id) != 1 {
		t.Fatal("missing pending receipt without raw payload")
	}
}
