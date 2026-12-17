package main

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	"github.com/agentydragon/ducktape/agentplane/net/peertls/testing"
	"github.com/agentydragon/ducktape/agentplane/notification_service/api/notifications/notificationspb"
	mailboxtesting "github.com/agentydragon/ducktape/agentplane/notification_service/internal/mailbox/testing"
	fixture "github.com/agentydragon/ducktape/agentplane/notification_service/internal/sources/github/testing" // Shared fake API server; avoids colliding with Go testing.
	dispatcherpb "github.com/agentydragon/ducktape/agentplane/session_dispatcher/dispatcher/api/session/session_dispatcherpb"
	"github.com/agentydragon/ducktape/agentplane/testing/eventually"
	"github.com/google/uuid"
	"google.golang.org/grpc"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
)

const (
	acceptanceRepositoryID = 100
	acceptanceInstallation = 11
	acceptancePullRequest  = 7
	acceptanceWebhookKey   = "test-webhook-secret!"
	acceptanceHeadSHA      = fixture.SHA
	acceptanceBaseSHA      = fixture.BaseSHA
)

const (
	acceptancePRPath           = "/repos/owner/repo/pulls/7"
	acceptanceConversationPath = "/repos/owner/repo/issues/7/comments"
	acceptanceInlinePath       = "/repos/owner/repo/pulls/7/comments"
	acceptanceReviewsPath      = "/repos/owner/repo/pulls/7/reviews"
	acceptanceChecksPath       = "/repos/owner/repo/commits/" + fixture.SHA + "/check-runs"
	acceptanceStatusesPath     = "/repos/owner/repo/commits/" + fixture.SHA + "/status"
)

func acceptanceOpenPullRequest() string {
	return fmt.Sprintf(`{"number":7,"state":"open","merged":false,"base":{"ref":"main","sha":%q},"mergeable":null,"head":{"sha":%q,"repo":{"id":100,"full_name":"owner/repo"}}}`,
		acceptanceBaseSHA, acceptanceHeadSHA)
}

func acceptanceMergedPullRequest() string {
	return fmt.Sprintf(`{"number":7,"state":"closed","merged":true,"base":{"ref":"main","sha":%q},"mergeable":null,"head":{"sha":%q,"repo":{"id":100,"full_name":"owner/repo"}}}`,
		acceptanceBaseSHA, acceptanceHeadSHA)
}

func acceptanceCheckRuns() string {
	return fmt.Sprintf(`{"total_count":1,"check_runs":[{"id":31,"name":"build","head_sha":%q,"status":"completed","conclusion":"success","details_url":"https://github.example.test/checks/31","started_at":"2026-10-27T00:00:00Z","completed_at":"2026-10-27T00:01:00Z"}]}`,
		acceptanceHeadSHA)
}

const acceptanceCommitStatuses = `{"sha":"` + fixture.SHA + `","state":"success","total_count":1,"statuses":[{"id":41,"context":"build/status","state":"success","target_url":"https://github.example.test/status","updated_at":"2026-10-27T00:01:00Z"}]}`

const acceptanceReviews = `[{"id":51,"user":{"id":101,"login":"reviewer"},"state":"APPROVED","commit_id":"` + fixture.SHA + `","submitted_at":"2026-10-27T00:02:00Z","body":"Looks good","html_url":"https://github.example.test/reviews/51"}]`

func clearGitHubAcceptanceState(t *testing.T) {
	t.Helper()
	// The service integration suite is serial. Keep its reused fixture IDs and shared observations isolated.
	if _, err := testDatabase(t).ExecContext(t.Context(), `TRUNCATE github_delivery, github_installation, github_repository CASCADE`); err != nil {
		t.Fatal(err)
	}
}

func postSignedGitHubDelivery(t *testing.T, service running, event string, payload any) {
	t.Helper()
	body, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	mac := hmac.New(sha256.New, []byte(acceptanceWebhookKey))
	_, _ = mac.Write(body)
	request, err := http.NewRequestWithContext(t.Context(), http.MethodPost, service.url+"/v1/webhooks/github", bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("X-GitHub-Event", event)
	request.Header.Set("X-GitHub-Delivery", uuid.NewString())
	request.Header.Set("X-Hub-Signature-256", "sha256="+hex.EncodeToString(mac.Sum(nil)))
	response, err := (&http.Client{Timeout: callDeadline}).Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusAccepted {
		t.Fatalf("signed %s webhook = %d, want 202", event, response.StatusCode)
	}
}

func githubSubscription(t *testing.T, service running, id string) map[string]any {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), callDeadline)
	defer cancel()
	stream, err := service.operator.WatchProviderSubscriptionStatus(ctx, &notificationspb.WatchProviderSubscriptionStatusRequest{SubscriptionIds: []string{id}})
	if err != nil {
		t.Fatal(err)
	}
	frame, err := stream.Recv()
	if err != nil {
		t.Fatal(err)
	}
	if len(frame.GetSnapshot().GetSubscriptions()) == 0 {
		return nil
	}
	data, err := protojson.Marshal(frame.GetSnapshot().GetSubscriptions()[0])
	if err != nil {
		t.Fatal(err)
	}
	var result map[string]any
	if err := json.Unmarshal(data, &result); err != nil {
		t.Fatal(err)
	}
	return result
}

func mailboxEvents(t *testing.T, dispatcher *mailboxDispatcher) []mailboxtesting.Entry {
	t.Helper()
	events := dispatcher.mailbox.Entries()
	for _, event := range events {
		if event.SessionID != testSession || event.Provider != "github" {
			t.Fatalf("unexpected mailbox destination %q or provider %q", event.SessionID, event.Provider)
		}
	}
	return events
}

func hasGitHubBaseline(subscription map[string]any) bool {
	github, ok := subscription["github"].(map[string]any)
	if !ok {
		return false
	}
	for _, field := range []string{"subject", "checkRuns", "commitStatuses", "reviews", "issueComments", "reviewComments"} {
		status, ok := github[field].(map[string]any)
		if !ok || status["lastSuccessAt"] == nil {
			return false
		}
	}
	return true
}

func queueGitHubAcceptanceCatchup(t *testing.T, service running, subscriptionID string) {
	t.Helper()
	// Seed a durable catch-up job, as creation, renewal or webhook ingress does. Cache expiry alone
	// never schedules a job; the old observations here ensure the pending job reads fresh facts.
	for _, statement := range []struct {
		query string
		args  []any
	}{
		{`UPDATE github_repository_access SET valid_until = now() - interval '1 second', next_attempt = NULL, claim = NULL, claim_until = NULL WHERE app_id = 42 AND repository_id = 100`, nil},
		{`UPDATE github_subject SET last_success_at = now() - interval '11 minutes', next_attempt = NULL, claim = NULL, claim_until = NULL WHERE repository_id = 100 AND kind = 'pull_request' AND subject_key = '7'`, nil},
		{`UPDATE github_commit_refresh SET last_success_at = now() - interval '11 minutes', next_attempt = NULL, claim = NULL, claim_until = NULL WHERE app_id = 42 AND repository_id = 100 AND subject_kind = 'pull_request' AND subject_key = '7'`, nil},
		{`UPDATE github_review_refresh SET last_success_at = now() - interval '11 minutes', next_attempt = NULL, claim = NULL, claim_until = NULL WHERE app_id = 42 AND repository_id = 100 AND subject_kind = 'pull_request' AND subject_key = '7'`, nil},
		{`UPDATE github_comment_refresh SET last_success_at = now() - interval '11 minutes', next_attempt = NULL, claim = NULL, claim_until = NULL WHERE app_id = 42 AND repository_id = 100 AND subject_key = '7'`, nil},
		{`UPDATE subscription SET next_attempt = now() WHERE id = $1`, []any{subscriptionID}},
	} {
		result, err := service.db.ExecContext(t.Context(), statement.query, statement.args...)
		if err != nil {
			t.Fatal(err)
		}
		rows, err := result.RowsAffected()
		if err != nil {
			t.Fatal(err)
		}
		if rows == 0 {
			t.Fatalf("pending-work fixture update affected no rows: %s", statement.query)
		}
	}
}

// recoveredGitHubFactSet is the payload of each observation by event name, checked to be of this App's repository and
// to name the subscription.
func recoveredGitHubFactSet(t *testing.T, events []mailboxtesting.Entry, subscriptionID string) map[string]map[string]any {
	t.Helper()
	facts := make(map[string]map[string]any, len(events))
	for _, event := range events {
		parts := strings.Split(event.SourceEventKey, ":")
		if len(parts) != 5 || parts[0] != "observation" || parts[1] != "42" || parts[2] != "100" {
			t.Errorf("source event key = %q, want an observation of App 42, repository 100", event.SourceEventKey)
			continue
		}
		if _, exists := facts[parts[3]]; exists {
			t.Fatalf("duplicate %s observation in the mailbox: %v", parts[3], events)
		}
		if sequence, err := strconv.ParseInt(parts[4], 10, 64); err != nil || sequence <= 0 {
			t.Errorf("observation sequence in %q", event.SourceEventKey)
		}
		if !slices.Contains(event.SubscriptionIDs, subscriptionID) {
			t.Errorf("observation %s did not name subscription %s: %v", event.SourceEventKey, subscriptionID, event.SubscriptionIDs)
		}
		var payload map[string]any
		if err := json.Unmarshal(event.Payload, &payload); err != nil {
			t.Fatalf("payload of %q: %v", event.SourceEventKey, err)
		}
		facts[parts[3]] = payload
	}
	return facts
}

func TestPendingGitHubCatchupSurvivesServiceRestartAndDeduplicatesLateWebhooks(t *testing.T) {
	clearGitHubAcceptanceState(t)
	api := fixture.NewFake(t)
	api.Respond(acceptancePRPath, http.StatusOK, nil, acceptanceOpenPullRequest())
	apiSettings := api.Serve()

	dispatcher := &mailboxDispatcher{provider: "github"}
	request := &notificationspb.CreateSubscriptionRequest{
		SessionId: testSession, IdempotencyKey: "pending-github-catchup",
		Source: &notificationspb.Source{Provider: &notificationspb.Source_Github{Github: &notificationspb.GitHubSource{
			Repository: "owner/repo",
			Subject: &notificationspb.GitHubSubject{Subject: &notificationspb.GitHubSubject_PullRequest{
				PullRequest: &notificationspb.PullRequestSubject{Number: acceptancePullRequest},
			}},
		}}},
	}
	subscriptionID := dispatcher.watch(t, request.Source)
	peers := peertlstesting.NewCA(t)
	dispatcherAddress := servePeer(t, peers, peertls.SessionDispatcherURI, func(server *grpc.Server) { dispatcherpb.RegisterSessionDispatcherServer(server, dispatcher) })
	tune := func(c *config) {
		apiSettings.AsyncReceipts = proto.Bool(true)
		c.settings.OperatorReaderServices = []string{peertls.AppURI}
		c.githubApp = apiSettings
		c.githubPrivateKey = fixture.KeyPEM()
		c.githubWebhookSecret = acceptanceWebhookKey
		c.settings.SessionDispatcher = dispatcherPeer(t, peers, dispatcherAddress)
	}
	service := start(t, tune)

	// The OPEN snapshot and empty GitHub collections establish a quiet baseline without webhook history.
	eventually.Eventually(t, "an empty GitHub baseline", func() bool {
		return hasGitHubBaseline(githubSubscription(t, service, subscriptionID))
	})
	if entries := mailboxEvents(t, dispatcher); len(entries) != 0 {
		t.Fatalf("baseline entries = %v, want a quiet OPEN state with no facts", entries)
	}
	var receipts int
	if err := service.db.QueryRowContext(t.Context(), `SELECT count(*) FROM github_delivery WHERE app_id = 42`).Scan(&receipts); err != nil {
		t.Fatal(err)
	}
	if receipts != 0 {
		t.Fatalf("baseline has %d webhook receipts, want none", receipts)
	}
	for _, path := range []string{acceptancePRPath, acceptanceChecksPath, acceptanceStatusesPath, acceptanceReviewsPath, acceptanceConversationPath, acceptanceInlinePath} {
		if count := api.Count(path); count == 0 {
			t.Errorf("baseline did not read %s", path)
		}
	}

	if err := service.stop(); !errors.Is(err, context.Canceled) {
		t.Fatalf("the baseline service stopped with %v, want cancellation", err)
	}
	api.Respond(acceptancePRPath, http.StatusOK, nil, acceptanceMergedPullRequest())
	api.Respond(acceptanceChecksPath, http.StatusOK, nil, acceptanceCheckRuns())
	api.Respond(acceptanceStatusesPath, http.StatusOK, nil, acceptanceCommitStatuses)
	api.Respond(acceptanceReviewsPath, http.StatusOK, nil, acceptanceReviews)
	// Exercise a timestamp that rounds up if a writer skips microsecond normalization.
	stamp := time.Now().UTC().Truncate(time.Microsecond).Add(999 * time.Nanosecond).Format(time.RFC3339Nano)
	conversation := map[string]any{"id": 61, "body": "Please explain", "created_at": stamp, "updated_at": stamp}
	inline := map[string]any{"id": 62, "body": "Fix this line", "path": "main.go", "line": 4, "created_at": stamp, "updated_at": stamp}
	for path, comment := range map[string]map[string]any{acceptanceConversationPath: conversation, acceptanceInlinePath: inline} {
		raw, err := json.Marshal([]any{comment})
		if err != nil {
			t.Fatal(err)
		}
		api.Respond(path, http.StatusOK, nil, string(raw))
	}
	queueGitHubAcceptanceCatchup(t, service, subscriptionID)

	// Startup must discover the recorded catch-up job without a new webhook, database notification or worker wake.
	service = restart(t, tune)
	var recovered []mailboxtesting.Entry
	eventually.Eventually(t, "six current GitHub facts read by the restarted source worker", func() bool {
		recovered = mailboxEvents(t, dispatcher)
		return len(recovered) == 6
	})
	var recoveredReceipts int
	if err := service.db.QueryRowContext(t.Context(), `SELECT count(*) FROM github_delivery WHERE app_id = 42`).Scan(&recoveredReceipts); err != nil {
		t.Fatal(err)
	}
	if recoveredReceipts != 0 {
		t.Fatalf("recovery used %d webhook receipts, want polling without a webhook", recoveredReceipts)
	}
	facts := recoveredGitHubFactSet(t, recovered, subscriptionID)
	checkRun, checkPresent := facts["check_run"]
	status, statusPresent := facts["status"]
	review, reviewPresent := facts["pull_request_review"]
	lifecycle, lifecyclePresent := facts["pull_request"]
	if facts["issue_comment"]["body"] != conversation["body"] || facts["pull_request_review_comment"]["path"] != inline["path"] {
		t.Errorf("recovered comments = %v, %v", facts["issue_comment"], facts["pull_request_review_comment"])
	}
	if len(facts) != 6 || !checkPresent || !statusPresent || !reviewPresent || !lifecyclePresent {
		t.Fatalf("recovered fact categories = %v, want check-run, status, review, lifecycle and both comment categories", facts)
	}
	if checkRun["id"] != float64(31) || checkRun["status"] != "completed" || checkRun["conclusion"] != "success" || checkRun["headSha"] != acceptanceHeadSHA {
		t.Errorf("recovered check-run = %v", checkRun)
	}
	if status["id"] != float64(41) || status["state"] != "success" || status["context"] != "build/status" || status["sha"] != acceptanceHeadSHA {
		t.Errorf("recovered commit status = %v", status)
	}
	if review["id"] != float64(51) || review["state"] != "APPROVED" || review["reviewer"].(map[string]any)["login"] != "reviewer" || review["commitSha"] != acceptanceHeadSHA {
		t.Errorf("recovered review = %v", review)
	}
	if lifecycle["state"] != "MERGED" || lifecycle["action"] != "closed" || lifecycle["headSha"] != acceptanceHeadSHA {
		t.Errorf("recovered lifecycle = %v", lifecycle)
	}

	// Late matching native webhooks traverse signed HTTP ingress after polling recovered the same facts.
	webhookBase := map[string]any{
		"installation": map[string]any{"id": acceptanceInstallation},
		"repository":   map[string]any{"id": acceptanceRepositoryID, "full_name": "owner/repo"},
	}
	checkWebhook := map[string]any{"action": "completed", "check_run": map[string]any{
		"id": 31, "name": "build", "head_sha": acceptanceHeadSHA, "status": "completed", "conclusion": "success",
		"details_url": "https://github.example.test/checks/31", "started_at": "2026-10-27T00:00:00Z", "completed_at": "2026-10-27T00:01:00Z",
	}}
	statusWebhook := map[string]any{
		"sha": acceptanceHeadSHA, "id": 41, "state": "success", "context": "build/status",
		"target_url": "https://github.example.test/status", "updated_at": "2026-10-27T00:01:00Z",
	}
	reviewWebhook := map[string]any{"action": "submitted", "pull_request": map[string]any{
		"number": acceptancePullRequest, "head": map[string]any{"sha": acceptanceHeadSHA},
	}, "review": map[string]any{
		"id": 51, "user": map[string]any{"id": 101, "login": "reviewer"}, "state": "approved",
		"commit_id": acceptanceHeadSHA, "submitted_at": "2026-10-27T00:02:00Z", "body": "Looks good",
		"html_url": "https://github.example.test/reviews/51",
	}}
	lifecycleWebhook := map[string]any{"action": "closed", "pull_request": map[string]any{
		"number": acceptancePullRequest, "state": "closed", "merged": true,
		"head": map[string]any{"sha": acceptanceHeadSHA}, "base": map[string]any{"ref": "main"},
	}}
	for event, details := range map[string]map[string]any{
		"issue_comment":               {"action": "created", "issue": map[string]any{"number": acceptancePullRequest, "pull_request": map[string]any{}}, "comment": conversation},
		"pull_request_review_comment": {"action": "created", "pull_request": reviewWebhook["pull_request"], "comment": inline},
		"check_run":                   checkWebhook, "status": statusWebhook, "pull_request_review": reviewWebhook, "pull_request": lifecycleWebhook,
	} {
		payload := make(map[string]any, len(webhookBase)+len(details))
		for key, value := range webhookBase {
			payload[key] = value
		}
		for key, value := range details {
			payload[key] = value
		}
		postSignedGitHubDelivery(t, service, event, payload)
	}
	eventually.Eventually(t, "late GitHub receipts processed", func() bool {
		var empty bool
		if err := service.db.QueryRowContext(t.Context(), "SELECT NOT EXISTS (SELECT 1 FROM github_delivery_work)").Scan(&empty); err != nil {
			t.Fatal(err)
		}
		return empty
	})
	if got := mailboxEvents(t, dispatcher); !reflect.DeepEqual(got, recovered) {
		t.Fatalf("late webhooks changed the recovered identities or payloads: %v", got)
	}
	var deliveries int
	if err := service.db.QueryRowContext(t.Context(), `SELECT count(*) FROM github_delivery WHERE app_id = 42`).Scan(&deliveries); err != nil {
		t.Fatal(err)
	}
	if deliveries != 6 {
		t.Errorf("accepted late webhook receipts = %d, want six", deliveries)
	}

	// Queue another explicit catch-up while stopped. Startup reads unchanged current state;
	// the recovered identities, cursors and payloads must remain stable.
	before := githubSubscription(t, service, subscriptionID)["lastSuccessAt"]
	if err := service.stop(); !errors.Is(err, context.Canceled) {
		t.Fatalf("the post-webhook service stopped with %v, want cancellation", err)
	}
	counts := map[string]int{}
	for _, path := range []string{acceptancePRPath, acceptanceChecksPath, acceptanceStatusesPath, acceptanceReviewsPath, acceptanceConversationPath, acceptanceInlinePath} {
		counts[path] = api.Count(path)
	}
	queueGitHubAcceptanceCatchup(t, service, subscriptionID)
	service = restart(t, tune)
	eventually.Eventually(t, "unchanged scheduled GitHub polls after restart", func() bool {
		for path, previous := range counts {
			if api.Count(path) <= previous {
				return false
			}
		}
		return githubSubscription(t, service, subscriptionID)["lastSuccessAt"] != before
	})
	if got := mailboxEvents(t, dispatcher); !reflect.DeepEqual(got, recovered) {
		t.Fatalf("unchanged polls changed recovered identities or payloads: %v", got)
	}
}
