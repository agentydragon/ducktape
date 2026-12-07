package main

import (
	"bytes"
	"testing"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protodesc"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/types/descriptorpb"
)

func TestRejectsUnsupportedShapes(t *testing.T) {
	optional := descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL
	repeated := descriptorpb.FieldDescriptorProto_LABEL_REPEATED
	message := descriptorpb.FieldDescriptorProto_TYPE_MESSAGE
	stringType := descriptorpb.FieldDescriptorProto_TYPE_STRING
	intType := descriptorpb.FieldDescriptorProto_TYPE_INT32
	for name, descriptor := range map[string]*descriptorpb.DescriptorProto{
		"integer":   {Name: proto.String("Record"), Field: []*descriptorpb.FieldDescriptorProto{{Name: proto.String("count"), Number: proto.Int32(1), Label: &optional, Type: &intType}}},
		"recursive": {Name: proto.String("Record"), Field: []*descriptorpb.FieldDescriptorProto{{Name: proto.String("child"), Number: proto.Int32(1), Label: &optional, Type: &message, TypeName: proto.String(".test.Record")}}},
		"map":       {Name: proto.String("Record"), Field: []*descriptorpb.FieldDescriptorProto{{Name: proto.String("entries"), Number: proto.Int32(1), Label: &repeated, Type: &message, TypeName: proto.String(".test.Record.EntriesEntry")}}, NestedType: []*descriptorpb.DescriptorProto{{Name: proto.String("EntriesEntry"), Options: &descriptorpb.MessageOptions{MapEntry: proto.Bool(true)}, Field: []*descriptorpb.FieldDescriptorProto{{Name: proto.String("key"), Number: proto.Int32(1), Label: &optional, Type: &stringType}, {Name: proto.String("value"), Number: proto.Int32(2), Label: &optional, Type: &stringType}}}}},
	} {
		t.Run(name, func(t *testing.T) {
			file, err := protodesc.NewFile(&descriptorpb.FileDescriptorProto{Name: proto.String("test.proto"), Package: proto.String("test"), Syntax: proto.String("proto3"), MessageType: []*descriptorpb.DescriptorProto{descriptor}}, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer func() {
				if recover() == nil {
					t.Error("unsupported shape did not fail")
				}
			}()
			emit(&bytes.Buffer{}, file.Messages().Get(0), "Parameters", make(map[protoreflect.FullName]bool))
		})
	}
}
