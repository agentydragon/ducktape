// Command credential_codegen projects the PolicyService protobuf credential into a Crossplane Go schema.
package main

import (
	"bytes"
	"fmt"
	"go/format"
	"os"
	"strings"
	"unicode"

	validate "buf.build/gen/go/bufbuild/protovalidate/protocolbuffers/go/buf/validate"
	policypb "github.com/agentydragon/ducktape/agentplane/policy/v1"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/types/descriptorpb"
)

func goName(name protoreflect.Name) string {
	var b strings.Builder
	upper := true
	for _, r := range string(name) {
		if r == '_' {
			upper = true
			continue
		}
		if upper {
			r = unicode.ToUpper(r)
			upper = false
		}
		b.WriteRune(r)
	}
	return b.String()
}

func rule(field protoreflect.FieldDescriptor) (bool, []string) {
	opts := field.Options().(*descriptorpb.FieldOptions)
	if !proto.HasExtension(opts, validate.E_Field) {
		return false, nil
	}
	ext := proto.GetExtension(opts, validate.E_Field).(proto.Message).ProtoReflect()
	desc := ext.Descriptor().Fields()
	required := ext.Get(desc.ByName("required")).Bool()
	str := desc.ByName("string")
	if ext.Has(str) {
		rules := ext.Get(str).Message()
		fields := rules.Descriptor().Fields()
		if rules.Get(fields.ByName("min_len")).Uint() > 0 {
			required = true
		}
		values := rules.Get(fields.ByName("in")).List()
		var items []string
		for i := 0; i < values.Len(); i++ {
			items = append(items, values.Get(i).String())
		}
		if len(items) > 0 {
			return true, items
		}
	}
	repeated := desc.ByName("repeated")
	if ext.Has(repeated) {
		rules := ext.Get(repeated).Message()
		if rules.Get(rules.Descriptor().Fields().ByName("min_items")).Uint() > 0 {
			required = true
		}
	}
	return required, nil
}

func emit(out *bytes.Buffer, msg protoreflect.MessageDescriptor, name string) {
	fmt.Fprintf(out, "type %s struct {\n", name)
	fields := msg.Fields()
	for i := 0; i < fields.Len(); i++ {
		f := fields.Get(i)
		required, values := rule(f)
		if f.ContainingOneof() != nil {
			required = false
		}
		if len(values) > 0 {
			fmt.Fprintf(out, "// +kubebuilder:validation:Enum=%s\n", strings.Join(values, ";"))
		}
		kind := "string"
		if f.Kind() != protoreflect.StringKind && f.Kind() != protoreflect.MessageKind {
			panic("unsupported credential field: " + string(f.FullName()))
		}
		if f.Kind() == protoreflect.MessageKind {
			kind = "*" + name + goName(f.Name())
		}
		if f.IsList() {
			kind = "[]" + strings.TrimPrefix(kind, "*")
		}
		jsonName := f.JSONName()
		if !required {
			jsonName += ",omitempty"
		}
		fmt.Fprintf(out, "%s %s `json:%q`\n", goName(f.Name()), kind, jsonName)
	}
	fmt.Fprintln(out, "}")
	for i := 0; i < fields.Len(); i++ {
		f := fields.Get(i)
		if f.Kind() == protoreflect.MessageKind {
			emit(out, f.Message(), name+goName(f.Name()))
		}
	}
}

func main() {
	var out bytes.Buffer
	fmt.Fprintln(&out, "// Code generated from PolicyService EgressCredentialSpec. DO NOT EDIT.\npackage v1alpha1")
	emit(&out, (&policypb.EgressCredentialSpec{}).ProtoReflect().Descriptor(), "EgressCredentialParameters")
	formatted, err := format.Source(out.Bytes())
	if err != nil {
		panic(err)
	}
	if _, err := os.Stdout.Write(formatted); err != nil {
		panic(err)
	}
}
