package sessionstore

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"maps"
	"strings"
	"testing"

	"github.com/agentydragon/ducktape/agentplane/sampler/internal/sqlcdb"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/testsupport"
	"github.com/agentydragon/ducktape/agentplane/sampler/protocol"
	"github.com/agentydragon/ducktape/agentplane/testing/metrics"
	"github.com/agentydragon/ducktape/agentplane/testing/postgres"
	"github.com/lib/pq"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
)

func beginWorkingSetFixture(t *testing.T, ctx context.Context, store *Store, session *Session, owner Owner) (string, []byte, *ProviderRequest) {
	t.Helper()
	source, err := store.Read(ctx, owner)
	if err != nil {
		t.Fatal(err)
	}
	request, preparation := providerAttemptTestPreparation(PendingIntentSampling)
	id, wire, _, err := store.BeginPreparedSampling(ctx, owner, source, request, preparation, providerAttemptTestPolicy())
	if err != nil {
		t.Fatal(err)
	}
	retained, err := store.LoadProviderRequest(ctx, session.ID, session.OwnerKey, id)
	if err != nil {
		t.Fatal(err)
	}
	if len(wire) == 0 || !bytes.Equal(wire, retained.Body) {
		t.Fatalf("provider body (%d bytes) differs from cold historical render (%d bytes)", len(wire), len(retained.Body))
	}
	intent, err := sqlcdb.New(store.DB()).GetIntent(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	stored, err := decodeProviderIntentRequest(PendingIntentSampling, intent.Request, intent.RecipeProto)
	if err != nil || stored.ProviderRequest == nil {
		t.Fatalf("stored request=%+v err=%v", stored, err)
	}
	return id, wire, stored.ProviderRequest
}

func finishWorkingSetFixture(t *testing.T, ctx context.Context, store *Store, owner Owner, id string) {
	t.Helper()
	if err := store.Finish(ctx, owner, id, testsupport.ResponsesResult(), nil, nil); err != nil {
		t.Fatal(err)
	}
}

func TestProviderRenderReusesWorkingSetAcrossContextChanges(t *testing.T) {
	store, session, owner := claimedSession(t)
	ctx := WithTurnCheckpoint(t.Context(), owner)
	const original = "fixture prompt before compaction"
	const extension = "fixture prompt extending the context"
	if err := store.AppendInput(ctx, owner, original); err != nil {
		t.Fatal(err)
	}
	id, _, _ := beginWorkingSetFixture(t, ctx, store, session, owner)
	finishWorkingSetFixture(t, ctx, store, owner, id)

	if err := store.AppendInput(ctx, owner, extension); err != nil {
		t.Fatal(err)
	}
	id, wire, recipe := beginWorkingSetFixture(t, ctx, store, session, owner)
	if !bytes.Contains(wire, []byte(original)) || !bytes.Contains(wire, []byte(extension)) {
		t.Fatal("extended body did not retain both prompts")
	}

	// Damage an immutable row in this test database so a SQL read and a
	// cache hit have observably different outcomes.
	var saved []byte
	if err := store.DB().QueryRowContext(ctx, `SELECT payload FROM sampler_content WHERE id=$1`, recipe.ProfileID).Scan(&saved); err != nil {
		t.Fatal(err)
	}
	postgres.Exec(t, store.DB(), `UPDATE sampler_content SET payload=$2 WHERE id=$1`, recipe.ProfileID, []byte("damaged profile"))
	_, cold, err := store.renderStartedProviderRequest(WithTurnCheckpoint(t.Context(), owner), owner, id, recipe)
	if err == nil || len(cold) != 0 {
		t.Fatalf("fresh turn with damaged row: %d bytes, %v", len(cold), err)
	}
	_, warm, err := store.renderStartedProviderRequest(ctx, owner, id, recipe)
	if err != nil || !bytes.Equal(wire, warm) {
		t.Fatalf("warm render failed to reuse the verified row: %d bytes, %v", len(warm), err)
	}
	postgres.Exec(t, store.DB(), `UPDATE sampler_content SET payload=$2 WHERE id=$1`, recipe.ProfileID, saved)

	// Even a fully warm working set must revalidate each context link.
	postgres.Exec(t, store.DB(), `UPDATE sampler_context SET item_count=item_count+1 WHERE id=$1`, recipe.ContextID)
	_, invalid, err := store.renderStartedProviderRequest(ctx, owner, id, recipe)
	if err == nil || len(invalid) != 0 {
		t.Fatalf("warm render accepted a broken context chain: %d bytes, %v", len(invalid), err)
	}
	postgres.Exec(t, store.DB(), `UPDATE sampler_context SET item_count=item_count-1 WHERE id=$1`, recipe.ContextID)
	finishWorkingSetFixture(t, ctx, store, owner, id)

	installSnapshotFixtureCompaction(t, store, owner)
	_, compact, _ := beginWorkingSetFixture(t, ctx, store, session, owner)
	if !bytes.Contains(compact, []byte("fixture-opaque-summary")) || bytes.Contains(compact, []byte(original)) {
		t.Fatal("provider render did not use the committed compacted prefix")
	}
}

func providerRenderCacheCounts(t *testing.T) map[string]int64 {
	t.Helper()
	got := metrics.Collect(t, integrationMetrics)["sampler_provider_render_cache_renders_total"]
	counts := make(map[string]int64)
	if sum, ok := got.Data.(metricdata.Sum[int64]); ok {
		for _, point := range sum.DataPoints {
			reuse, _ := point.Attributes.Value("reuse")
			result, _ := point.Attributes.Value("result")
			counts[reuse.AsString()+"/"+result.AsString()] = point.Value
		}
	}
	return counts
}

func TestProviderRenderBypassesOversizedWorkingSet(t *testing.T) {
	store, session, owner := claimedSession(t)
	ctx := WithTurnCheckpoint(t.Context(), owner)
	counts := providerRenderCacheCounts(t)
	id, _, _ := beginWorkingSetFixture(t, ctx, store, session, owner)
	counts["cold/retained"]++
	if got := providerRenderCacheCounts(t); !maps.Equal(got, counts) {
		t.Fatalf("cold render counters = %v, want %v", got, counts)
	}
	checkpoint := turnCheckpoint(ctx)
	if checkpoint.providerContent.Load() == nil {
		t.Fatal("initial render did not retain a working set")
	}
	finishWorkingSetFixture(t, ctx, store, owner, id)
	large := strings.Repeat("x", 1<<20)
	if err := store.AppendInput(ctx, owner, large); err != nil {
		t.Fatal(err)
	}
	id, wire, recipe := beginWorkingSetFixture(t, ctx, store, session, owner)
	if !bytes.Contains(wire, []byte(large)) {
		t.Fatal("oversized render lost the input")
	}
	if checkpoint.providerContent.Load() != nil {
		t.Fatal("oversized render retained a partial or stale working set")
	}
	counts["hit/oversized"]++
	if got := providerRenderCacheCounts(t); !maps.Equal(got, counts) {
		t.Fatalf("warm oversized render counters = %v, want %v", got, counts)
	}
	_, cold, err := store.renderStartedProviderRequest(ctx, owner, id, recipe)
	if err != nil || !bytes.Equal(wire, cold) {
		t.Fatalf("oversized rerender = %d bytes, %v", len(cold), err)
	}
	counts["cold/oversized"]++
	if got := providerRenderCacheCounts(t); !maps.Equal(got, counts) {
		t.Fatalf("cold oversized render counters = %v, want %v", got, counts)
	}
}

func TestProviderWorkingSetSurvivesRollbackAndDispatchFences(t *testing.T) {
	store, dsn := newTestStoreWithDSN(t)
	session := openSessionForStore(t, store, "")
	owner := claim(t, store, session)
	ctx := WithTurnCheckpoint(t.Context(), owner)
	id, _, _ := beginWorkingSetFixture(t, ctx, store, session, owner)
	published := turnCheckpoint(ctx).providerContent.Load()
	if published == nil {
		t.Fatal("initial render did not retain a working set")
	}
	counts := providerRenderCacheCounts(t)
	finishWorkingSetFixture(t, ctx, store, owner, id)
	if err := store.AppendInput(ctx, owner, "fixture projection that must roll back"); err != nil {
		t.Fatal(err)
	}

	connector, err := pq.NewConnector(dsn)
	if err != nil {
		t.Fatal(err)
	}
	fault := &handoffConnector{Connector: connector, mode: "commit-rolled-back"}
	writer := *store
	writer.db = sql.OpenDB(fault)
	defer writer.db.Close()
	before := tableRowCount(t, store, "sampler_content")
	request, preparation := providerAttemptTestPreparation(PendingIntentSampling)
	id, wire, snapshot, err := writer.BeginPreparedSampling(ctx, owner, snapshotFixtureRead(t, store, owner), request, preparation, providerAttemptTestPolicy())
	if !fault.injected || err == nil || id != "" || len(wire) != 0 || snapshot != nil {
		t.Fatalf("rolled-back begin: id=%q wire=%d bytes snapshot=%t fault=%t err=%v", id, len(wire), snapshot != nil, fault.injected, err)
	}
	if tableRowCount(t, store, "sampler_content") != before || turnCheckpoint(ctx).providerContent.Load() != published {
		t.Fatal("rolled-back begin changed durable content or the verified working set")
	}

	// Commit a new recipe without the turn cache. Rendering it after an
	// interrupt must leave newly fetched rows unpublished.
	id, _, recipe := beginWorkingSetFixture(t, t.Context(), store, session, owner)
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	_, body, err := store.renderStartedProviderRequest(canceled, owner, id, recipe)
	if len(body) != 0 || !errors.Is(err, context.Canceled) || turnCheckpoint(ctx).providerContent.Load() != published {
		t.Fatalf("canceled render altered the working set or returned bytes: %d bytes, %v", len(body), err)
	}
	postgres.Exec(t, store.DB(), `UPDATE sampler_provider_attempt SET lease_until=clock_timestamp()-interval '1 second' WHERE intent_id=$1`, id)
	_, body, err = store.renderStartedProviderRequest(ctx, owner, id, recipe)
	if len(body) != 0 || !errors.Is(err, protocol.ErrPrecondition) || turnCheckpoint(ctx).providerContent.Load() != published {
		t.Fatalf("expired attempt altered the working set or returned bytes: %d bytes, %v", len(body), err)
	}
	postgres.Exec(t, store.DB(), `UPDATE sampler_provider_attempt SET lease_until=clock_timestamp()+interval '1 minute' WHERE intent_id=$1`, id)
	if _, err := store.RequestInterrupt(ctx, owner.ConversationID, owner.Generation); err != nil {
		t.Fatal(err)
	}
	_, body, err = store.renderStartedProviderRequest(ctx, owner, id, recipe)
	var pending InterruptPendingError
	if len(body) != 0 || !errors.As(err, &pending) || turnCheckpoint(ctx).providerContent.Load() != published {
		t.Fatalf("interrupted render altered the working set or returned bytes: %d bytes, %v", len(body), err)
	}
	if got := providerRenderCacheCounts(t); !maps.Equal(got, counts) {
		t.Fatalf("ineligible or rejected renders changed counters from %v to %v", counts, got)
	}
}

func TestProviderRenderDoesNotReuseAnotherOwnersWorkingSet(t *testing.T) {
	store, session, owner := claimedSession(t)
	ctx := WithTurnCheckpoint(t.Context(), owner)
	id, _, oldRecipe := beginWorkingSetFixture(t, ctx, store, session, owner)
	finishWorkingSetFixture(t, ctx, store, owner, id)
	if err := store.Release(ctx, owner); err != nil {
		t.Fatal(err)
	}
	newOwner := claim(t, store, session)
	id, wire, recipe := beginWorkingSetFixture(t, t.Context(), store, session, newOwner)
	if recipe.ProfileID != oldRecipe.ProfileID {
		t.Fatal("owner change did not preserve the fixture profile")
	}
	published := turnCheckpoint(ctx).providerContent.Load()

	_, stale, err := store.renderStartedProviderRequest(ctx, owner, id, recipe)
	if !errors.Is(err, protocol.ErrPrecondition) || len(stale) != 0 {
		t.Fatalf("stale owner rendered %d bytes, err=%v", len(stale), err)
	}
	_, cold, err := store.renderStartedProviderRequest(ctx, newOwner, id, recipe)
	if err != nil || !bytes.Equal(cold, wire) || turnCheckpoint(ctx).providerContent.Load() != published {
		t.Fatalf("new owner did not render independently: %d bytes, %v", len(cold), err)
	}

	// A borrowed checkpoint from the old lease must miss the new
	// owner's lookup, even for a profile with the same content ID.
	postgres.Exec(t, store.DB(), `UPDATE sampler_content SET payload=$2 WHERE id=$1`, recipe.ProfileID, []byte("damaged profile"))
	_, body, err := store.renderStartedProviderRequest(ctx, newOwner, id, recipe)
	if err == nil || len(body) != 0 {
		t.Fatalf("new owner reused another lease's verified row: %d bytes, %v", len(body), err)
	}
}
