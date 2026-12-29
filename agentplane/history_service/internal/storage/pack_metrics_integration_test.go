package storage

import (
	"strings"
	"testing"

	historypb "github.com/agentydragon/ducktape/agentplane/history_service/api/history_servicepb"
	"github.com/agentydragon/ducktape/agentplane/journal/eventblock"
	eventlogpb "github.com/agentydragon/ducktape/agentplane/proto/event_log"
	"github.com/agentydragon/ducktape/agentplane/testing/metrics"
	"github.com/google/uuid"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	"google.golang.org/protobuf/proto"
)

func TestAppendMetricsTrackActualSizesAndPackingWrites(t *testing.T) {
	provider, reader := metrics.New(t)
	appendMetrics, err := NewAppendMetrics(provider.Meter("history-storage-test"))
	if err != nil {
		t.Fatal(err)
	}
	packer, err := eventblock.NewPacker(eventblock.Profile{TargetBytes: 1 << 20, TargetEntries: 8, Codec: "zstd", Level: 3})
	if err != nil {
		t.Fatal(err)
	}
	store := NewStore(testDB(t), Options{
		FollowLimits:  testFollowLimits,
		AppendMetrics: appendMetrics,
		EventPackers:  map[historypb.EventKind]*eventblock.Packer{historypb.EventKind_EVENT_KIND_NATIVE: packer},
	})
	sessionID := opened(t, store)
	appendRange := func(first, last uint64, trigger AppendTrigger) []*eventlogpb.EventEntry {
		t.Helper()
		entries := make([]*eventlogpb.EventEntry, 0, last-first+1)
		for cursor := first; cursor <= last; cursor++ {
			entries = append(entries, nativeEntry(cursor, strings.Repeat("same-frame-", 96)))
		}
		if _, err := store.AppendWithTrigger(t.Context(), sessionID, entries, trigger); err != nil {
			t.Fatal(err)
		}
		return entries
	}
	first := appendRange(1, 3, AppendTriggerRunnerDrain)
	second := appendRange(4, 5, AppendTriggerHeartbeat)
	third := appendRange(6, 13, AppendTriggerEntryLimit)
	var wantWireBytes int64
	allEntries := append(append(append([]*eventlogpb.EventEntry{}, first...), second...), third...)
	for _, entry := range allEntries {
		wantWireBytes += int64(proto.Size(entry))
	}

	export := metrics.Collect(t, reader)
	appendEntriesMetric := export["agentplane_history_append_entries"]
	entriesData, ok := appendEntriesMetric.Data.(metricdata.Histogram[int64])
	if !ok || appendEntriesMetric.Unit != "{event}" || len(entriesData.DataPoints) != 3 {
		t.Fatalf("append entries metric = %+v, want three {event} samples", appendEntriesMetric)
	}
	wantBatches := map[string]int64{"runner_drain": 3, "heartbeat": 2, "entry_limit": 8}
	for _, point := range entriesData.DataPoints {
		trigger, hasTrigger := point.Attributes.Value(attribute.Key("trigger"))
		writer, hasWriter := point.Attributes.Value(attribute.Key("writer"))
		if !hasTrigger || !hasWriter || writer.AsString() != "runner" || point.Count != 1 || point.Sum != wantBatches[trigger.AsString()] {
			t.Errorf("append entry sample = %+v, want one runner append with a known trigger", point)
		}
		delete(wantBatches, trigger.AsString())
	}
	if len(wantBatches) != 0 {
		t.Errorf("append entry triggers missing: %v", wantBatches)
	}
	wireData, ok := export["agentplane_history_append_wire_bytes"].Data.(metricdata.Histogram[int64])
	if !ok || len(wireData.DataPoints) != 3 {
		t.Fatalf("append wire bytes metric = %+v, want three samples", export["agentplane_history_append_wire_bytes"])
	}
	var gotWireBytes int64
	for _, point := range wireData.DataPoints {
		gotWireBytes += point.Sum
	}
	if gotWireBytes != wantWireBytes {
		t.Errorf("wire bytes = %d, want exact new EventEntry bytes %d", gotWireBytes, wantWireBytes)
	}

	for _, name := range []string{"agentplane_history_pack_fresh_entries", "agentplane_history_pack_old_entries"} {
		metric := export[name]
		data, ok := metric.Data.(metricdata.Histogram[int64])
		if !ok || metric.Unit != "{event}" || len(data.DataPoints) != 1 {
			t.Fatalf("%s = %+v, want one per-kind histogram", name, metric)
		}
		point := data.DataPoints[0]
		kind, exists := point.Attributes.Value(attribute.Key("kind"))
		if !exists || kind.AsString() != "NATIVE" || point.Count != 4 {
			t.Errorf("%s sample = %+v, want four NATIVE cut inputs", name, point)
		}
		wantSum := int64(13)
		if name == "agentplane_history_pack_old_entries" {
			wantSum = 8
		}
		if point.Sum != wantSum {
			t.Errorf("%s sum = %d, want %d", name, point.Sum, wantSum)
		}
	}
	frame, err := marshal(first[0])
	if err != nil {
		t.Fatal(err)
	}
	for name, wantSum := range map[string]int64{
		"agentplane_history_pack_fresh_wire_bytes": wantWireBytes,
		"agentplane_history_pack_old_wire_bytes":   int64(len(frame)) * 8,
	} {
		metric := export[name]
		data, ok := metric.Data.(metricdata.Histogram[int64])
		if !ok || metric.Unit != "By" || len(data.DataPoints) != 1 || data.DataPoints[0].Count != 4 || data.DataPoints[0].Sum != wantSum {
			t.Errorf("%s = %+v, want four per-kind samples totalling %d bytes", name, metric, wantSum)
		}
	}

	cutData, ok := export["agentplane_history_pack_cuts_total"].Data.(metricdata.Sum[int64])
	if !ok {
		t.Fatalf("pack cut metric = %+v", export["agentplane_history_pack_cuts_total"])
	}
	wantOutcomes := map[string]int64{
		packOutcomePartialBelowHalf:   1,
		packOutcomePartialTooFewFresh: 2,
		packOutcomeFullSealed:         1,
	}
	for _, point := range cutData.DataPoints {
		kind, hasKind := point.Attributes.Value(attribute.Key("kind"))
		outcome, hasOutcome := point.Attributes.Value(attribute.Key("outcome"))
		if !hasKind || !hasOutcome || kind.AsString() != "NATIVE" || point.Value != wantOutcomes[outcome.AsString()] {
			t.Errorf("pack cut sample = %+v, want a known NATIVE outcome", point)
		}
		delete(wantOutcomes, outcome.AsString())
	}
	if len(wantOutcomes) != 0 {
		t.Errorf("pack cut outcomes missing: %v", wantOutcomes)
	}

	storageData, ok := export["agentplane_history_storage_events_total"].Data.(metricdata.Sum[int64])
	if !ok {
		t.Fatalf("storage events metric = %+v", export["agentplane_history_storage_events_total"])
	}
	wantOperations := map[string]int64{
		storageOperationOrdinaryInsert:      10,
		storageOperationPackedFresh:         3,
		storageOperationPackedOldTailDelete: 5,
	}
	for _, point := range storageData.DataPoints {
		kind, hasKind := point.Attributes.Value(attribute.Key("kind"))
		operation, hasOperation := point.Attributes.Value(attribute.Key("operation"))
		if !hasKind || !hasOperation || kind.AsString() != "NATIVE" || point.Value != wantOperations[operation.AsString()] {
			t.Errorf("storage operation sample = %+v, want a known NATIVE operation", point)
		}
		delete(wantOperations, operation.AsString())
	}
	if len(wantOperations) != 0 {
		t.Errorf("storage operations missing: %v", wantOperations)
	}
	if raw, blocks := packedRows(t, store, sessionID); raw != 5 || blocks != 1 {
		t.Errorf("stored shape = %d ordinary rows, %d blocks; want 5 and 1", raw, blocks)
	}
}

func TestPackCutMetricsRecordOldTailReadFailures(t *testing.T) {
	packer, err := eventblock.NewPacker(eventblock.Profile{TargetBytes: 1 << 20, TargetEntries: 8, Codec: "zstd", Level: 3})
	if err != nil {
		t.Fatal(err)
	}
	db := testDB(t)
	id := uuid.New()
	cut := []tailFrame{
		{cursor: 1, size: 100, stored: 100},
		{cursor: 2, size: 100, stored: 100, payload: []byte("fresh frame")},
	}

	tx, err := db.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	changed := &appendMeasurements{}
	if err := writeCut(t.Context(), tx, id, historypb.EventKind_EVENT_KIND_NATIVE, packer, cut, eventblock.Seal, changed); err == nil {
		t.Fatal("writeCut accepted an old tail row that no longer exists")
	}
	if err := tx.Rollback(); err != nil {
		t.Fatal(err)
	}
	if got := changed.packCuts[packCutKey{kind: historypb.EventKind_EVENT_KIND_NATIVE, outcome: packOutcomeOldTailChanged}]; got != 1 {
		t.Fatalf("old tail mismatch outcomes = %d, want one", got)
	}

	closed, err := db.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := closed.Rollback(); err != nil {
		t.Fatal(err)
	}
	readError := &appendMeasurements{}
	if err := writeCut(t.Context(), closed, id, historypb.EventKind_EVENT_KIND_NATIVE, packer, cut, eventblock.Seal, readError); err == nil {
		t.Fatal("writeCut succeeded with a closed transaction")
	}
	if got := readError.packCuts[packCutKey{kind: historypb.EventKind_EVENT_KIND_NATIVE, outcome: packOutcomeOldTailReadError}]; got != 1 {
		t.Fatalf("old tail read error outcomes = %d, want one", got)
	}
}
