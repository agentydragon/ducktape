package github

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/github_observer/internal/sources/github/storagecodec"
	"github.com/agentydragon/ducktape/agentplane/github_observer/storagepb"

	"github.com/agentydragon/ducktape/agentplane/github_observer/observerconfig"
	retentionpb "github.com/agentydragon/ducktape/agentplane/proto/retention"
	"github.com/agentydragon/ducktape/agentplane/testing/postgres"
	"google.golang.org/protobuf/types/known/durationpb"
)

func retainFor(facts, bodies time.Duration) *observerconfig.GitHub {
	period := func(d time.Duration) *retentionpb.Retention {
		return &retentionpb.Retention{Period: &retentionpb.Retention_Duration{Duration: durationpb.New(d)}}
	}
	return &observerconfig.GitHub{Retention: &observerconfig.GitHubRetention{Facts: period(facts), RawBodies: period(bodies)}}
}

func retainIndefinitely() *observerconfig.GitHub {
	forever := func() *retentionpb.Retention {
		return &retentionpb.Retention{Period: &retentionpb.Retention_Indefinite_{Indefinite: &retentionpb.Retention_Indefinite{}}}
	}
	return &observerconfig.GitHub{Retention: &observerconfig.GitHubRetention{Facts: forever(), RawBodies: forever()}}
}

func TestCleanupUsesConfiguredGitHubRetentionWithoutEnablingProvider(t *testing.T) {
	h := newHarness(t)
	maintenance := Maintenance{Fanout: h.provider.fanout, Retention: retainFor(3*time.Hour, 3*time.Hour)}
	repositoryID := seedMergeabilityHistory(t, h)
	postgres.Exec(h.t, h.db, `INSERT INTO github_delivery
		(app_id, delivery_id, installation_id, event, digest, raw_body, fact_proto, received_at)
		VALUES (42, '00000000-0000-0000-0000-000000000001', 42, 'issue_comment', 'digest', '{}', $1, now() - interval '4 hours'),
		(42, '00000000-0000-0000-0000-000000000002', 42, 'issue_comment', 'digest', '{}', $1, now() - interval '2 hours')`, retentionFact(t))
	if err := maintenance.Cleanup(t.Context()); err != nil {
		t.Fatal(err)
	}
	if count := postgres.Count(t, h.db, `SELECT count(*) FROM github_delivery WHERE app_id = 42`); count != 1 {
		t.Fatalf("retained %d receipts, want only the two-hour-old receipt", count)
	}
	if count := postgres.Count(t, h.db, `SELECT count(*) FROM github_mergeability_event WHERE repository_id = $1`, repositoryID); count != 0 {
		t.Fatalf("retained %d expired mergeability transitions, want none", count)
	}
	var snapshotState string
	if err := h.db.QueryRowContext(t.Context(), `SELECT state FROM github_pull_request WHERE repository_id = $1`, repositoryID).Scan(&snapshotState); err != nil {
		t.Fatal(err)
	}
	if snapshotState != "OPEN" {
		t.Fatalf("pull request snapshot state = %q, want OPEN after transition cleanup", snapshotState)
	}
	postgres.Exec(h.t, h.db, `DELETE FROM github_delivery WHERE app_id = 42`)
}

func TestPayloadRetentionExpiresBodiesBeforeFactReceipts(t *testing.T) {
	_, factWire, err := storagecodec.EncodeFact([]byte(`{"action":"created"}`))
	if err != nil {
		t.Fatal(err)
	}
	h := newHarness(t)
	repositoryID := seedMergeabilityHistory(t, h)
	maintenance := Maintenance{Fanout: h.provider.fanout, Retention: retainFor(7*time.Hour, 3*time.Hour)}
	postgres.Exec(h.t, h.db, `INSERT INTO github_delivery
		(app_id, delivery_id, installation_id, repository_id, event, digest, raw_body, fact_proto, received_at)
		VALUES
		(44, '00000000-0000-0000-0000-000000000041', 44, $1, 'issue_comment', 'old-digest', '{"comment":"archive"}', $2, now() - interval '4 hours'),
		(44, '00000000-0000-0000-0000-000000000042', 44, $1, 'issue_comment', 'new-digest', '{"comment":"recent"}', $2, now() - interval '2 hours')`, repositoryID, factWire)
	if err := maintenance.Cleanup(t.Context()); err != nil {
		t.Fatal(err)
	}
	var oldBodyExpired bool
	var oldFact []byte
	if err := h.db.QueryRowContext(t.Context(), `SELECT raw_body IS NULL, fact_proto FROM github_delivery WHERE app_id = 44 AND delivery_id = '00000000-0000-0000-0000-000000000041'`).
		Scan(&oldBodyExpired, &oldFact); err != nil {
		t.Fatal(err)
	}
	oldFact, err = storagecodec.ReadFact(oldFact)
	if err != nil {
		t.Fatal(err)
	}
	var fact struct {
		Action string `json:"action"`
	}
	if err := json.Unmarshal(oldFact, &fact); err != nil {
		t.Fatal(err)
	}
	if !oldBodyExpired || fact.Action != "created" {
		t.Fatalf("old body expired = %v, fact = %s", oldBodyExpired, oldFact)
	}
	var recentBodyPresent bool
	if err := h.db.QueryRowContext(t.Context(), `SELECT raw_body IS NOT NULL FROM github_delivery WHERE app_id = 44 AND delivery_id = '00000000-0000-0000-0000-000000000042'`).
		Scan(&recentBodyPresent); err != nil {
		t.Fatal(err)
	}
	if !recentBodyPresent {
		t.Fatal("body younger than its retention window expired")
	}
	if count := postgres.Count(t, h.db, `SELECT count(*) FROM github_delivery WHERE app_id = 44`); count != 2 {
		t.Fatalf("retained %d fact receipts, want both", count)
	}
	if count := postgres.Count(t, h.db, `SELECT count(*) FROM github_mergeability_event WHERE repository_id = $1`, repositoryID); count != 1 {
		t.Fatalf("retained %d mergeability transitions, want the seven-day fact lifetime", count)
	}
	postgres.Exec(h.t, h.db, `DELETE FROM github_delivery WHERE app_id = 44`)
}

func TestInfiniteGitHubRetentionKeepsRawReceiptsAndMergeabilityHistory(t *testing.T) {
	h := newHarness(t)
	maintenance := Maintenance{Fanout: h.provider.fanout, Retention: retainIndefinitely()}
	// Identities archived under an earlier finite fact policy must still age out.
	postgres.Exec(t, h.db, `INSERT INTO github_expired_delivery (app_id, delivery_id, digest, last_arrival_at)
		VALUES (43, gen_random_uuid(), 'old', now() - interval '2 hours'),
		       (43, gen_random_uuid(), 'recent', now() - interval '30 minutes')`)
	repositoryID := seedMergeabilityHistory(t, h)
	h.follow(pullRequestSource(7))
	postgres.Exec(h.t, h.db, `INSERT INTO github_delivery
		(app_id, delivery_id, installation_id, event, digest, raw_body, fact_proto, received_at)
		VALUES (43, '00000000-0000-0000-0000-000000000003', 43, 'issue_comment', 'digest', '{}', $1, now() - interval '4000 days')`, retentionFact(t))
	if err := maintenance.Cleanup(t.Context()); err != nil {
		t.Fatal(err)
	}
	if postgres.Count(t, h.db, `SELECT count(*) FROM github_expired_delivery WHERE app_id = 43`) != 1 ||
		postgres.Count(t, h.db, `SELECT count(*) FROM github_expired_delivery WHERE app_id = 43 AND digest = 'recent'`) != 1 {
		t.Fatal("cleanup must keep only the recent identity")
	}
	if count := postgres.Count(t, h.db, `SELECT count(*) FROM github_delivery WHERE app_id = 43`); count != 1 {
		t.Fatalf("retained %d raw receipts, want 1", count)
	}
	if count := postgres.Count(t, h.db, `SELECT count(*) FROM github_mergeability_event WHERE repository_id = $1`, repositoryID); count != 1 {
		t.Fatalf("retained %d mergeability transitions with infinite retention, want 1", count)
	}
	postgres.Exec(h.t, h.db, `DELETE FROM github_delivery WHERE app_id = 43`)
}

func seedMergeabilityHistory(t *testing.T, h *harness) int64 {
	t.Helper()
	repositoryID := time.Now().UnixNano()
	t.Cleanup(func() {
		for _, query := range []string{
			`DELETE FROM github_mergeability_event WHERE repository_id = $1`,
			`DELETE FROM github_pull_request WHERE repository_id = $1`,
			`DELETE FROM github_repository WHERE repository_id = $1`,
		} {
			if _, err := h.db.ExecContext(context.Background(), query, repositoryID); err != nil {
				t.Errorf("cleanup retention fixture: %v", err)
			}
		}
	})
	postgres.Exec(h.t, h.db, `INSERT INTO github_repository (repository_id, full_name) VALUES ($1, 'owner/retention')`, repositoryID)
	postgres.Exec(h.t, h.db, `INSERT INTO github_pull_request
		(repository_id, number, base_ref, head_sha, base_sha, state, mergeability,
		 last_settled_mergeability, snapshot_version, observed_at)
		VALUES ($1, 7, 'main', repeat('a', 40), repeat('b', 40), 'OPEN', 'CONFLICTING', 'CONFLICTING', 1, now())`, repositoryID)
	wire, err := storagecodec.EncodeObservation(&storagepb.Observation{
		Value: &storagepb.Observation_Mergeability{Mergeability: &storagepb.Mergeability{
			PreviousMergeability: new("UNKNOWN"), Mergeability: new("CONFLICTING"),
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	postgres.Exec(h.t, h.db, `INSERT INTO github_mergeability_event
		(app_id, installation_id, repository_id, pull_request_number, payload_proto, created_at)
		VALUES (42, 42, $1, 7, $2,
			now() - interval '4 hours')`, repositoryID, wire)
	return repositoryID
}

func retentionFact(t *testing.T) []byte {
	t.Helper()
	_, wire, err := storagecodec.EncodeFact([]byte("{}"))
	if err != nil {
		t.Fatal(err)
	}
	return wire
}
