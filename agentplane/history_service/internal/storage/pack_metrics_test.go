package storage

import (
	"testing"

	historypb "github.com/agentydragon/ducktape/agentplane/history_service/api/history/history_servicepb"
	"github.com/agentydragon/ducktape/agentplane/journal/eventblock"
)

func TestPartialSealLimitReportsFirstFailedGate(t *testing.T) {
	packer, err := eventblock.NewPacker(eventblock.Profile{TargetBytes: 1 << 20, TargetEntries: 16, Codec: "zstd", Level: 3})
	if err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		name         string
		entries      int
		fresh        int
		oldBytes     int64
		freshBytes   int64
		wantLimit    int64
		wantOutcomes string
	}{
		{name: "below half target", entries: 7, fresh: 7, freshBytes: 8 << 10, wantOutcomes: packOutcomePartialBelowHalf},
		{name: "too few fresh", entries: 8, fresh: 7, freshBytes: 8 << 10, wantOutcomes: packOutcomePartialTooFewFresh},
		{name: "old input exceeds fresh", entries: 8, fresh: 8, oldBytes: 5 << 10, freshBytes: 4 << 10, wantOutcomes: packOutcomePartialOldBytes},
		{name: "input over byte limit", entries: 18, fresh: 8, oldBytes: 32 << 10, freshBytes: 40 << 10, wantOutcomes: packOutcomePartialInputTooLarge},
		{name: "eligible", entries: 8, fresh: 8, oldBytes: 1 << 10, freshBytes: 4 << 10, wantLimit: 3 << 10},
	} {
		t.Run(test.name, func(t *testing.T) {
			limit, outcome := partialSealLimit(test.entries, test.fresh, test.oldBytes, test.freshBytes, packer)
			if limit != test.wantLimit || outcome != test.wantOutcomes {
				t.Fatalf("partialSealLimit() = (%d, %q), want (%d, %q)", limit, outcome, test.wantLimit, test.wantOutcomes)
			}
		})
	}
}

func TestPackingMetricKindsExcludeUnpackableEvents(t *testing.T) {
	if _, ok := packableKindMetricLabel(historypb.EventKind_EVENT_KIND_UNSPECIFIED); ok {
		t.Fatal("unspecified observations are not packable event kinds")
	}
	if _, ok := packableKindMetricLabel(historypb.EventKind(-1)); ok {
		t.Fatal("unknown observations are not packable event kinds")
	}
	if got, ok := packableKindMetricLabel(historypb.EventKind_EVENT_KIND_BOUNDARY_RECORD); !ok || got != "BOUNDARY_RECORD" {
		t.Fatalf("BoundaryRecord metric label = %q, %v", got, ok)
	}
}

func TestAppendTriggerMetricLabelBoundsUnknownInput(t *testing.T) {
	if got := appendTriggerMetricLabel(AppendTrigger("untrusted-trigger")); got != string(AppendTriggerUnknown) {
		t.Fatalf("unknown trigger label = %q", got)
	}
}
