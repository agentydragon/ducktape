package storage

import (
	"context"
	"fmt"
	"time"

	historypb "github.com/agentydragon/ducktape/agentplane/history_service/api/history/history_servicepb"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
)

// AppendTrigger identifies the bounded ingress condition that flushed an append.
type AppendTrigger string

const (
	AppendTriggerUnknown      AppendTrigger = "unknown"
	AppendTriggerSamplerBatch AppendTrigger = "sampler_batch"
	AppendTriggerEntryLimit   AppendTrigger = "entry_limit"
	AppendTriggerByteLimit    AppendTrigger = "byte_limit"
	AppendTriggerHeartbeat    AppendTrigger = "heartbeat"
	AppendTriggerRunnerDrain  AppendTrigger = "runner_drain"
	AppendTriggerEOF          AppendTrigger = "eof"
	AppendTriggerSeal         AppendTrigger = "seal"
)

const (
	packOutcomePackingDisabled       = "packing_disabled"
	packOutcomeOversizedFrame        = "oversized_frame"
	packOutcomeFullSealed            = "full_sealed"
	packOutcomePartialSealed         = "partial_sealed"
	packOutcomePartialBelowHalf      = "partial_below_half_target"
	packOutcomePartialTooFewFresh    = "partial_too_few_fresh"
	packOutcomePartialOldBytes       = "partial_old_bytes_exceed_fresh"
	packOutcomePartialInputTooLarge  = "partial_input_over_limit"
	packOutcomePartialSizeRejected   = "partial_size_rejected"
	packOutcomeFullSizeRejected      = "full_compression_rejected"
	packOutcomePartialEncodeRejected = "partial_encode_error"
	packOutcomeFullEncodeRejected    = "full_encode_error"
	packOutcomeOldTailReadError      = "old_tail_read_error"
	packOutcomeOldTailChanged        = "old_tail_changed"
)

const (
	storageOperationOrdinaryInsert           = "ordinary_insert"
	storageOperationPackedFresh              = "packed_fresh"
	storageOperationPackedOldTailDelete      = "packed_old_tail_delete"
	storageOperationSettledFresh             = "settled_fresh"
	storageOperationSettlementSurvivorInsert = "settlement_survivor_insert"
)

// AppendMetrics records append sizes, packing decisions and downstream event age.
type AppendMetrics struct {
	eventAge         metric.Float64Histogram
	appendEntries    metric.Int64Histogram
	appendWireBytes  metric.Int64Histogram
	packFreshEntries metric.Int64Histogram
	packFreshBytes   metric.Int64Histogram
	packOldEntries   metric.Int64Histogram
	packOldBytes     metric.Int64Histogram
	packCuts         metric.Int64Counter
	storageEvents    metric.Int64Counter
}

// NewAppendMetrics creates the instruments used by the live History append path.
func NewAppendMetrics(meter metric.Meter) (*AppendMetrics, error) {
	appendEntries, err := meter.Int64Histogram("agentplane_history_append_entries",
		metric.WithDescription("Newly committed History cursors per append; exact replays are excluded."),
		metric.WithUnit("{event}"),
		metric.WithExplicitBucketBoundaries(1, 2, 4, 8, 16, 32, 64, 128, 256, 512, 1024))
	if err != nil {
		return nil, fmt.Errorf("create History append entries histogram: %w", err)
	}
	appendWireBytes, err := meter.Int64Histogram("agentplane_history_append_wire_bytes",
		metric.WithDescription("Serialized EventEntry bytes for newly committed cursors per append, before provider body canonicalization."),
		metric.WithUnit("By"),
		metric.WithExplicitBucketBoundaries(1<<10, 4<<10, 16<<10, 64<<10, 256<<10, 1<<20, 4<<20, 8<<20))
	if err != nil {
		return nil, fmt.Errorf("create History append wire bytes histogram: %w", err)
	}
	packFreshEntries, err := meter.Int64Histogram("agentplane_history_pack_fresh_entries",
		metric.WithDescription("Fresh EventEntry frames in each per-kind packing cut."),
		metric.WithUnit("{event}"),
		metric.WithExplicitBucketBoundaries(0, 1, 2, 4, 8, 16, 32, 64, 128, 256))
	if err != nil {
		return nil, fmt.Errorf("create History pack fresh entries histogram: %w", err)
	}
	packFreshBytes, err := meter.Int64Histogram("agentplane_history_pack_fresh_wire_bytes",
		metric.WithDescription("Serialized stored EventEntry bytes for fresh frames in each per-kind packing cut."),
		metric.WithUnit("By"),
		metric.WithExplicitBucketBoundaries(1<<10, 4<<10, 16<<10, 64<<10, 256<<10, 1<<20, 4<<20, 8<<20))
	if err != nil {
		return nil, fmt.Errorf("create History pack fresh bytes histogram: %w", err)
	}
	packOldEntries, err := meter.Int64Histogram("agentplane_history_pack_old_entries",
		metric.WithDescription("Previously stored ordinary EventEntry rows in each per-kind packing cut."),
		metric.WithUnit("{event}"),
		metric.WithExplicitBucketBoundaries(0, 1, 2, 4, 8, 16, 32, 64, 128, 256))
	if err != nil {
		return nil, fmt.Errorf("create History pack old entries histogram: %w", err)
	}
	packOldBytes, err := meter.Int64Histogram("agentplane_history_pack_old_wire_bytes",
		metric.WithDescription("Previously stored payload bytes in each per-kind packing cut, measured with octet_length(payload)."),
		metric.WithUnit("By"),
		metric.WithExplicitBucketBoundaries(1<<10, 4<<10, 16<<10, 64<<10, 256<<10, 1<<20, 4<<20, 8<<20))
	if err != nil {
		return nil, fmt.Errorf("create History pack old bytes histogram: %w", err)
	}
	packCuts, err := meter.Int64Counter("agentplane_history_pack_cuts_total",
		metric.WithDescription("Per-kind append packing cuts by their mutually exclusive decision outcome."),
		metric.WithUnit("{cut}"))
	if err != nil {
		return nil, fmt.Errorf("create History pack cuts counter: %w", err)
	}
	storageEvents, err := meter.Int64Counter("agentplane_history_storage_events_total",
		metric.WithDescription("Committed History events by storage operation and EventKind."),
		metric.WithUnit("{event}"))
	if err != nil {
		return nil, fmt.Errorf("create History storage events counter: %w", err)
	}
	eventAge, err := meter.Float64Histogram("agentplane_history_sampler_event_age_seconds",
		metric.WithDescription("Age of Sampler events at durable History append or Thread projection commit"),
		metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(.001, .005, .01, .025, .05, .1, .25, .5, 1, 2.5, 5, 10, 20, 30, 60, 120, 300, 600))
	if err != nil {
		return nil, fmt.Errorf("create Sampler event age histogram: %w", err)
	}
	return &AppendMetrics{
		eventAge:      eventAge,
		appendEntries: appendEntries, appendWireBytes: appendWireBytes,
		packFreshEntries: packFreshEntries, packFreshBytes: packFreshBytes,
		packOldEntries: packOldEntries, packOldBytes: packOldBytes,
		packCuts: packCuts, storageEvents: storageEvents,
	}, nil
}

type packCutKey struct {
	kind    historypb.EventKind
	outcome string
}

type storageEventKey struct {
	kind      historypb.EventKind
	operation string
}

type packInputMeasurement struct {
	kind           historypb.EventKind
	freshEntries   int64
	freshWireBytes int64
	oldEntries     int64
	oldWireBytes   int64
}

// appendMeasurements is private to one Store.Append transaction. It contains no row or Session IDs.
type appendMeasurements struct {
	samplerTimes []time.Time
	writer       string
	entries      int64
	wireBytes    int64
	packCuts     map[packCutKey]int64
	storageOps   map[storageEventKey]int64
	packInputs   []packInputMeasurement
}

func (m *appendMeasurements) addPackCut(kind historypb.EventKind, outcome string) {
	if m == nil {
		return
	}
	if m.packCuts == nil {
		m.packCuts = make(map[packCutKey]int64)
	}
	m.packCuts[packCutKey{kind: kind, outcome: outcome}]++
}

func (m *appendMeasurements) addStorageEvent(kind historypb.EventKind, operation string, count int64) {
	if m == nil || count == 0 {
		return
	}
	if m.storageOps == nil {
		m.storageOps = make(map[storageEventKey]int64)
	}
	m.storageOps[storageEventKey{kind: kind, operation: operation}] += count
}

func (m *appendMeasurements) addPackInput(kind historypb.EventKind, freshEntries, oldEntries int64, freshWireBytes, oldWireBytes int64) {
	if m == nil {
		return
	}
	m.packInputs = append(m.packInputs, packInputMeasurement{
		kind: kind, freshEntries: freshEntries, freshWireBytes: freshWireBytes,
		oldEntries: oldEntries, oldWireBytes: oldWireBytes,
	})
}

func (m *AppendMetrics) record(ctx context.Context, trigger AppendTrigger, measured *appendMeasurements, committed bool) {
	if m == nil || measured == nil {
		return
	}
	ctx = context.WithoutCancel(ctx)
	if committed && len(measured.samplerTimes) > 0 {
		now := time.Now()
		stage := metric.WithAttributes(attribute.String("stage", "append"))
		for _, at := range measured.samplerTimes {
			m.eventAge.Record(ctx, max(0, now.Sub(at).Seconds()), stage)
		}
	}
	for _, input := range measured.packInputs {
		kind, ok := packableKindMetricLabel(input.kind)
		if !ok {
			continue
		}
		attributes := metric.WithAttributes(attribute.String("kind", kind))
		m.packFreshEntries.Record(ctx, input.freshEntries, attributes)
		m.packFreshBytes.Record(ctx, input.freshWireBytes, attributes)
		m.packOldEntries.Record(ctx, input.oldEntries, attributes)
		m.packOldBytes.Record(ctx, input.oldWireBytes, attributes)
	}
	for key, count := range measured.packCuts {
		kind, ok := packableKindMetricLabel(key.kind)
		if !ok {
			continue
		}
		m.packCuts.Add(ctx, count, metric.WithAttributes(
			attribute.String("kind", kind),
			attribute.String("outcome", key.outcome),
		))
	}
	if !committed {
		return
	}
	if measured.entries > 0 {
		attributes := metric.WithAttributes(
			attribute.String("writer", measured.writer),
			attribute.String("trigger", appendTriggerMetricLabel(trigger)),
		)
		m.appendEntries.Record(ctx, measured.entries, attributes)
		m.appendWireBytes.Record(ctx, measured.wireBytes, attributes)
	}
	for key, count := range measured.storageOps {
		kind, ok := packableKindMetricLabel(key.kind)
		if !ok {
			continue
		}
		m.storageEvents.Add(ctx, count, metric.WithAttributes(
			attribute.String("kind", kind),
			attribute.String("operation", key.operation),
		))
	}
}

func appendTriggerMetricLabel(trigger AppendTrigger) string {
	switch trigger {
	case AppendTriggerSamplerBatch,
		AppendTriggerEntryLimit,
		AppendTriggerByteLimit,
		AppendTriggerHeartbeat,
		AppendTriggerRunnerDrain,
		AppendTriggerEOF,
		AppendTriggerSeal:
		return string(trigger)
	default:
		return string(AppendTriggerUnknown)
	}
}

func appendWriterMetricLabel(store *Store, writer Writer) string {
	switch writer := writer.(type) {
	case IdentityWriter, ServiceAccountWriter:
		return "runner"
	case ServiceWriter:
		if store.isSamplerWriter(writer) {
			return "sampler"
		}
		return "service"
	default:
		return "unknown"
	}
}

func packableKindMetricLabel(kind historypb.EventKind) (string, bool) {
	name, ok := historypb.EventKind_name[int32(kind)]
	if !ok || kind == historypb.EventKind_EVENT_KIND_UNSPECIFIED {
		return "", false
	}
	return name[len("EVENT_KIND_"):], true
}

// RecordCommit observes only retained events from successfully committed
// Thread pages. Empty metadata updates and settled gaps have no event time.
func (p FoldPage) RecordCommit(ctx context.Context) {
	if p.samplerMetrics == nil || len(p.Entries) == 0 {
		return
	}
	now := time.Now()
	ctx = context.WithoutCancel(ctx)
	stage := metric.WithAttributes(attribute.String("stage", "thread"))
	for _, entry := range p.Entries {
		if at := entry.GetEvent().GetAt(); at.IsValid() {
			p.samplerMetrics.eventAge.Record(ctx, max(0, now.Sub(at.AsTime()).Seconds()), stage)
		}
	}
}
