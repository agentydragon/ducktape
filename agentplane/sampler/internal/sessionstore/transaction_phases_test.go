package sessionstore

import (
	"context"
	"errors"
	"maps"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/sampler/internal/testsupport"
	"github.com/agentydragon/ducktape/agentplane/testing/metrics"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
)

func contextTransactionPhaseCounts(t *testing.T, outcome string) map[string]uint64 {
	t.Helper()
	measured := metrics.Collect(t, integrationMetrics)["sampler_context_transaction_phase_seconds"]
	counts := make(map[string]uint64)
	if histogram, ok := measured.Data.(metricdata.Histogram[float64]); ok {
		for _, point := range histogram.DataPoints {
			group, _ := point.Attributes.Value("operation_group")
			result, _ := point.Attributes.Value("outcome")
			if group.AsString() == "read" && result.AsString() == outcome {
				phase, _ := point.Attributes.Value("phase")
				counts[phase.AsString()] = point.Count
			}
		}
	}
	return counts
}

func assertContextTransactionPhaseCounts(t *testing.T, outcome string, before, want map[string]uint64) {
	t.Helper()
	delta := contextTransactionPhaseCounts(t, outcome)
	for phase, count := range delta {
		if count == before[phase] {
			delete(delta, phase)
		} else {
			delta[phase] -= before[phase]
		}
	}
	if !maps.Equal(delta, want) {
		t.Fatalf("new %s phase observations = %v, want %v", outcome, delta, want)
	}
}

func TestCodeModeTransactionCountsExpiredOwnerAsLeaseLost(t *testing.T) {
	store, session, owner := claimedSession(t)
	count := func() int64 {
		measured := metrics.Collect(t, integrationMetrics)["code_mode_transactions_total"]
		if sum, ok := measured.Data.(metricdata.Sum[int64]); ok {
			for _, point := range sum.DataPoints {
				operation, _ := point.Attributes.Value("operation")
				outcome, _ := point.Attributes.Value("outcome")
				if operation.AsString() == "sampler.code_mode_cancel" && outcome.AsString() == "lease_lost" {
					return point.Value
				}
			}
		}
		return 0
	}
	before := count()
	expireLease(t, store, session)
	var lost *LostOwnershipError
	if err := store.CancelCodeModeCell(t.Context(), owner, "fixture-cell"); !errors.As(err, &lost) {
		t.Fatalf("cancel error = %v, want LostOwnershipError", err)
	}
	if got := count() - before; got != 1 {
		t.Fatalf("new lease_lost observations = %d, want 1", got)
	}
}

func TestContextTransactionPhasesForRetainedContext(t *testing.T) {
	store, _, owner := claimedSession(t)
	if err := store.AppendInput(t.Context(), owner, "retained input"); err != nil {
		t.Fatal(err)
	}
	before := contextTransactionPhaseCounts(t, "ok")
	conversation, err := store.Read(t.Context(), owner)
	if err != nil {
		t.Fatal(err)
	}
	if conversation.Transcript.RecordCount() == 0 {
		t.Fatal("read returned an empty transcript")
	}
	assertContextTransactionPhaseCounts(t, "ok", before, map[string]uint64{
		"conversation_lock": 1, "context_refs": 1, "context_content_fetch": 1, "context_restore": 1,
	})
}

func TestContextTransactionPhasesOnTimeout(t *testing.T) {
	for _, tc := range []struct {
		name, lock, waitPhase string
		args                  func(Owner) []any
		want                  map[string]uint64
	}{
		{
			name:      "conversation row",
			lock:      "SELECT id FROM sampler_conversation WHERE id=$1 FOR UPDATE",
			args:      func(owner Owner) []any { return []any{owner.ConversationID} },
			waitPhase: "conversation_lock",
			want:      map[string]uint64{"conversation_lock": 1},
		},
		{
			name:      "context references",
			lock:      "LOCK TABLE sampler_context IN ACCESS EXCLUSIVE MODE",
			args:      func(Owner) []any { return nil },
			waitPhase: "context_refs",
			want:      map[string]uint64{"conversation_lock": 1, "context_refs": 1, "context_restore": 1},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store, _, owner := claimedSession(t)
			if err := store.AppendInput(t.Context(), owner, "retained input"); err != nil {
				t.Fatal(err)
			}
			tx, err := store.DB().BeginTx(t.Context(), nil)
			if err != nil {
				t.Fatal(err)
			}
			defer tx.Rollback()
			if _, err := tx.ExecContext(t.Context(), tc.lock, tc.args(owner)...); err != nil {
				t.Fatal(err)
			}

			before := contextTransactionPhaseCounts(t, "error")
			findLog := testsupport.CaptureLogs(t)
			// Exceed the slow transaction threshold while the fixture holds its lock.
			store.operationTimeout = 1500 * time.Millisecond
			if _, err := store.Read(t.Context(), owner); !errors.Is(err, context.DeadlineExceeded) {
				t.Fatalf("read error = %v, want deadline exceeded", err)
			}
			assertContextTransactionPhaseCounts(t, "error", before, tc.want)
			record := findLog("slow PostgreSQL transaction")
			if record["operation"] != "sampler.read" || record["succeeded"] != false || record["pg_backend_pid"] == nil {
				t.Fatalf("slow transaction metadata = %v", record)
			}
			if millis, ok := record[tc.waitPhase+"_ms"].(int64); !ok || millis < 1000 {
				t.Fatalf("slow transaction did not attribute the wait to %s: %v", tc.waitPhase, record)
			}
			if _, ok := record["context_content_fetch_ms"]; ok {
				t.Fatalf("slow transaction included an unattempted fetch: %v", record)
			}
		})
	}
}
