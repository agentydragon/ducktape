package rpc

import (
	historypb "github.com/agentydragon/ducktape/agentplane/history_service/api/history/history_servicepb"
	"github.com/mennanov/fmutils"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/fieldmaskpb"
)

// summaryFields is the set of SessionSummary fields a selected watch sends. A watch compares and sends only
// these, so a change to any other field is invisible to it.
type summaryFields struct {
	mask fmutils.NestedMask
}

// newSummaryFields validates the request's field mask: an empty set, unknown paths, and paths through a repeated
// field are INVALID_ARGUMENT. `session_id` is always included, since a frame must say which summary it is.
func newSummaryFields(requested *fieldmaskpb.FieldMask) (summaryFields, error) {
	if len(requested.GetPaths()) == 0 {
		return summaryFields{}, status.Error(codes.InvalidArgument, "selected summaries need a field_mask naming the SessionSummary fields to watch")
	}
	mask := proto.Clone(requested).(*fieldmaskpb.FieldMask)
	if !mask.IsValid(&historypb.SessionSummary{}) {
		return summaryFields{}, status.Errorf(codes.InvalidArgument, "field_mask %q is not a set of SessionSummary field paths", mask.GetPaths())
	}
	mask.Paths = append(mask.Paths, "session_id")
	// Filter requires valid, normalized paths.
	mask.Normalize()
	return summaryFields{mask: fmutils.NestedMaskFromPaths(mask.GetPaths())}, nil
}

// apply reduces the summary to the fields in the set, in place, and returns it. Absent fields stay absent, so a
// frame never confuses "not requested" with "cleared": every requested field is in it, at its default if unset.
// The caller owns the summary, as it does a row it has just read.
func (f summaryFields) apply(row *historypb.SessionSummary) *historypb.SessionSummary {
	f.mask.Filter(row)
	return row
}

// delta replaces changed top-level fields, including absent fields that must be cleared. Both rows
// have already been reduced to the requested paths, so nested unselected data is never exposed.
func (f summaryFields) delta(before, after *historypb.SessionSummary) *historypb.SessionSummaryUpdate {
	var changed []string
	descriptor := after.ProtoReflect().Descriptor().Fields()
	for i := 0; i < descriptor.Len(); i++ {
		name := string(descriptor.Get(i).Name())
		if name == "session_id" {
			continue
		}
		mask := fmutils.NestedMaskFromPaths([]string{name})
		left := proto.Clone(before).(*historypb.SessionSummary)
		right := proto.Clone(after).(*historypb.SessionSummary)
		mask.Filter(left)
		mask.Filter(right)
		if !proto.Equal(left, right) {
			changed = append(changed, name)
		}
	}
	paths := append([]string{"session_id"}, changed...)
	row := proto.Clone(after).(*historypb.SessionSummary)
	fmutils.NestedMaskFromPaths(paths).Filter(row)
	return &historypb.SessionSummaryUpdate{Summary: row, ChangedFields: changed}
}
