// Package fieldmask validates gRPC resource read projections.
package fieldmask

import (
	"strings"

	"github.com/mennanov/fmutils"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/types/known/fieldmaskpb"
)

// ForResource validates a read mask and keeps key, the resource identifier. A nil mask means all fields.
// Apply the returned mask to caller-authorized results.
//
// Deviation: unlike standard FieldMask validation, read projections allow paths through repeated
// messages. The projection applies the remaining path to each element. Maps remain terminal fields.
func ForResource(requested *fieldmaskpb.FieldMask, resource proto.Message, key string) (fmutils.NestedMask, error) {
	if requested == nil {
		return nil, nil
	}
	desc := resource.ProtoReflect().Descriptor()
	var invalid []string
	for _, path := range requested.Paths {
		if !validReadPath(desc, path) {
			invalid = append(invalid, path)
		}
	}
	if len(requested.Paths) == 0 || len(invalid) != 0 {
		return nil, status.Errorf(codes.InvalidArgument, "invalid field_mask for %s: %q", desc.Name(), invalid)
	}
	mask := proto.CloneOf(requested)
	mask.Paths = append(mask.Paths, key)
	mask.Normalize()
	return fmutils.NestedMaskFromPaths(mask.Paths), nil
}

func validReadPath(desc protoreflect.MessageDescriptor, path string) bool {
	for {
		name, tail, nested := strings.Cut(path, ".")
		field := desc.Fields().ByName(protoreflect.Name(name))
		if field == nil {
			return false
		}
		if !nested {
			return true
		}
		if field.IsMap() || field.Message() == nil {
			return false
		}
		desc, path = field.Message(), tail
	}
}
