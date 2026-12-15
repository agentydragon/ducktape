package rpc

import (
	"testing"
	"time"

	historypb "github.com/agentydragon/ducktape/agentplane/history_service/api/history/history_servicepb"
	sessionpb "github.com/agentydragon/ducktape/agentplane/proto/session"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/fieldmaskpb"
	"google.golang.org/protobuf/types/known/timestamppb"
)

// summary returns a fresh row each call, since `apply` reduces its argument in place.
func summary(committed, folded, lastCursor uint64, lastEvent time.Time, model string) *historypb.SessionSummary {
	return &historypb.SessionSummary{
		SessionId:       "11111111-1111-1111-1111-111111111111",
		CommittedCursor: committed,
		FoldedThrough:   folded,
		LastEventAt:     timestamppb.New(lastEvent),
		Attached: &sessionpb.Attached{
			LastCursor:   lastCursor,
			ActiveTurnId: "turn-1",
			Spec:         &sessionpb.SessionSpec{Model: model, Cwd: "/work", Instructions: "static instructions"},
		},
	}
}

func fieldsFor(t *testing.T, paths ...string) summaryFields {
	t.Helper()
	fields, err := newSummaryFields(&fieldmaskpb.FieldMask{Paths: paths})
	if err != nil {
		t.Fatal(err)
	}
	return fields
}

func TestAFrameCarriesOnlyTheRequestedFieldsAndTheSessionID(t *testing.T) {
	row := summary(9, 7, 7, time.Unix(100, 0), "model-a")
	want := &historypb.SessionSummary{
		SessionId:   row.GetSessionId(),
		LastEventAt: row.GetLastEventAt(),
		Attached:    &sessionpb.Attached{Spec: &sessionpb.SessionSpec{Model: "model-a"}},
	}
	got := fieldsFor(t, "last_event_at", "attached.spec.model").apply(row)
	if !proto.Equal(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
}

func TestAWholeFieldIncludesItsNestedFields(t *testing.T) {
	whole := summary(9, 7, 7, time.Unix(100, 0), "model-a").GetAttached()
	// "attached" covers the narrower path, however the caller spells the set.
	got := fieldsFor(t, "attached.spec.model", "attached").apply(summary(9, 7, 7, time.Unix(100, 0), "model-a"))
	if !proto.Equal(got.GetAttached(), whole) || got.GetCommittedCursor() != 0 {
		t.Fatalf("got %v", got)
	}
}

func TestChangesOutsideTheSetLeaveTheFrameUnchanged(t *testing.T) {
	sidebar := fieldsFor(t, "last_event_at", "attached.spec.model", "attached.active_turn_id")
	cursors := fieldsFor(t, "committed_cursor")
	t0, t1 := time.Unix(100, 0), time.Unix(101, 0)
	before := func() *historypb.SessionSummary { return summary(9, 7, 7, t0, "model-a") }
	// Only progress counters moved, as on every committed event of a running Session.
	counters := func() *historypb.SessionSummary { return summary(10, 8, 8, t0, "model-a") }
	if !proto.Equal(sidebar.apply(before()), sidebar.apply(counters())) {
		t.Fatal("a counter-only change must not change the frame")
	}
	if proto.Equal(cursors.apply(before()), cursors.apply(counters())) {
		t.Fatal("a reader that asks for the cursor must see it change")
	}
	if proto.Equal(sidebar.apply(before()), sidebar.apply(summary(9, 7, 7, t1, "model-a"))) {
		t.Fatal("a change inside the set must change the frame")
	}
}

func TestDeltaCarriesOnlyChangedFieldsAndMarksClears(t *testing.T) {
	fields := fieldsFor(t, "last_event_at", "attached.spec.model", "idle_since")
	before := fields.apply(summary(9, 7, 7, time.Unix(100, 0), "model-a"))
	before.IdleSince = timestamppb.New(time.Unix(90, 0))
	after := fields.apply(summary(10, 8, 8, time.Unix(101, 0), "model-a"))
	update := summaryDelta(before, after)
	want := &historypb.SessionSummaryUpdate{
		Summary:       &historypb.SessionSummary{SessionId: after.SessionId, LastEventAt: after.LastEventAt},
		ChangedFields: []string{"last_event_at", "idle_since"},
	}
	if !proto.Equal(update, want) {
		t.Fatalf("got %v, want %v", update, want)
	}
	changedModel := fields.apply(summary(10, 8, 8, time.Unix(101, 0), "model-b"))
	update = summaryDelta(after, changedModel)
	if len(update.ChangedFields) != 1 || update.ChangedFields[0] != "attached" || update.Summary.GetAttached().GetSpec().GetModel() != "model-b" {
		t.Fatalf("nested change: %v", update)
	}
}

func TestSummaryDeltaDistinguishesAbsentAndDefaultValues(t *testing.T) {
	fields := fieldsFor(t, "projection_epoch", "committed_cursor", "attached.spec.model")
	before := fields.apply(summary(9, 7, 7, time.Unix(100, 0), "model-a"))
	after := fields.apply(summary(0, 8, 8, time.Unix(101, 0), "model-b"))
	after.ProjectionEpoch = new("")
	want := &historypb.SessionSummaryUpdate{
		ChangedFields: []string{"committed_cursor", "projection_epoch", "attached"},
		Summary: &historypb.SessionSummary{
			SessionId: after.SessionId, ProjectionEpoch: new(""),
			Attached: &sessionpb.Attached{Spec: &sessionpb.SessionSpec{Model: "model-b"}},
		},
	}
	if got := summaryDelta(before, after); !proto.Equal(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	cleared := proto.CloneOf(after)
	cleared.ProjectionEpoch = nil
	want = &historypb.SessionSummaryUpdate{
		ChangedFields: []string{"projection_epoch"},
		Summary:       &historypb.SessionSummary{SessionId: after.SessionId},
	}
	if got := summaryDelta(after, cleared); !proto.Equal(got, want) {
		t.Fatalf("clear: got %v, want %v", got, want)
	}
}

func TestASetThatNamesNoSummaryFieldIsRefused(t *testing.T) {
	sets := map[string]*fieldmaskpb.FieldMask{
		"absent":                   nil,
		"empty":                    {},
		"unknown":                  {Paths: []string{"last_event_at", "no_such_field"}},
		"unknown nested":           {Paths: []string{"last_event_at", "attached.no_such_field"}},
		"through a scalar":         {Paths: []string{"attached.spec.model.length"}},
		"JSON spelling, not proto": {Paths: []string{"lastEventAt"}},
	}
	for name, set := range sets {
		t.Run(name, func(t *testing.T) {
			if _, err := newSummaryFields(set); status.Code(err) != codes.InvalidArgument {
				t.Fatalf("got %v, want InvalidArgument", err)
			}
		})
	}
}
