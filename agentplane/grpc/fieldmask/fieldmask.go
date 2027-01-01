// Package fieldmask validates gRPC resource read projections.
package fieldmask

import (
	"github.com/mennanov/fmutils"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/fieldmaskpb"
)

// ForResource validates a read mask and keeps key, the resource identifier. A nil mask means all fields.
// Apply the returned mask to caller-authorized results.
func ForResource(requested *fieldmaskpb.FieldMask, resource proto.Message, key string) (fmutils.NestedMask, error) {
	if requested == nil {
		return nil, nil
	}
	mask := proto.CloneOf(requested)
	if len(mask.Paths) == 0 || !mask.IsValid(resource) {
		return nil, status.Errorf(codes.InvalidArgument, "invalid field_mask for %s: %q", resource.ProtoReflect().Descriptor().Name(), mask.Paths)
	}
	mask.Paths = append(mask.Paths, key)
	mask.Normalize()
	return fmutils.NestedMaskFromPaths(mask.Paths), nil
}
