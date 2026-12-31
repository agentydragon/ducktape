// Package protosettings decodes YAML (or JSON) settings files into protobuf messages and checks their protovalidate
// rules.
//
// Fields the schema doesn't define are logged at warning and dropped: a settings ConfigMap updates in place, so a pod
// restarting on the previous release can read a file written for the next one.
package protosettings

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"slices"
	"strconv"

	"buf.build/go/protovalidate"
	"buf.build/go/protoyaml"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
	"gopkg.in/yaml.v3"
)

var (
	ErrMultipleDocuments = errors.New("settings file must contain exactly one YAML document")
	ErrInvalidYAML       = errors.New("invalid YAML")
	ErrInvalidSettings   = errors.New("invalid settings")
)

// Load decodes path into message and checks the message's protovalidate rules. Errors carry path:line:col; a rule
// violation also wraps the *protovalidate.ValidationError.
func Load(path string, message proto.Message) error {
	if err := Decode(path, message); err != nil {
		return err
	}
	var violations *protovalidate.ValidationError
	if err := protovalidate.Validate(message); !errors.As(err, &violations) {
		if err != nil {
			return fmt.Errorf("%w: %w", ErrInvalidSettings, err)
		}
		return nil
	}
	// Decode again with protoyaml's validator, only to place each violation at its path:line:col.
	contents, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	options := protoyaml.UnmarshalOptions{Path: path, DiscardUnknown: true, Validator: rules{}}
	located := options.Unmarshal(contents, message.ProtoReflect().New().Interface())
	if located == nil {
		located = violations
	}
	return fmt.Errorf("%w: %w", ErrInvalidSettings, locatedViolations{located: located, violations: violations})
}

// Decode reads path into message without checking its rules, for settings completed from another source first.
// Unknown fields in a strict message or its descendants are errors rather than warnings.
func Decode(path string, message proto.Message, strictMessages ...protoreflect.FullName) error {
	contents, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	var document yaml.Node
	if err := one(contents, &document); err != nil {
		return err
	}
	for _, field := range unknownFields(&document, message.ProtoReflect().Descriptor(), "", strictMessages, false, true) {
		if field.strict {
			return fmt.Errorf("%w: unknown field %s", ErrInvalidSettings, field.path)
		}
		slog.Warn("ignoring unknown settings field", "path", path, "field", field.path)
	}
	if null := nullString(&document, message.ProtoReflect().Descriptor(), ""); null != "" {
		return fmt.Errorf("%w: %s: null is not a string", ErrInvalidSettings, null)
	}
	options := protoyaml.UnmarshalOptions{Path: path, DiscardUnknown: true}
	if err := options.Unmarshal(contents, message); err != nil {
		return fmt.Errorf("%w: %w", ErrInvalidSettings, err)
	}
	return nil
}

// locatedViolations reads as protoyaml's positioned report and unwraps to the violations.
type locatedViolations struct {
	located    error
	violations *protovalidate.ValidationError
}

func (e locatedViolations) Error() string { return e.located.Error() }
func (e locatedViolations) Unwrap() error { return e.violations }

// Validate checks message's protovalidate rules.
func Validate(message proto.Message) error {
	if err := protovalidate.Validate(message); err != nil {
		return fmt.Errorf("%w: %w", ErrInvalidSettings, err)
	}
	return nil
}

// rules adapts protovalidate to protoyaml, which maps each violation to its YAML position.
type rules struct{}

func (rules) Validate(message proto.Message) error { return protovalidate.Validate(message) }

func one(contents []byte, document *yaml.Node) error {
	decoder := yaml.NewDecoder(bytes.NewReader(contents))
	if err := decoder.Decode(document); err != nil {
		return fmt.Errorf("%w: %w", ErrInvalidYAML, err)
	}
	var extra yaml.Node
	if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) {
		if err != nil {
			return fmt.Errorf("%w: %w", ErrInvalidYAML, err)
		}
		return ErrMultipleDocuments
	}
	return nil
}

// unknownFields lists the dotted paths of mapping keys that name no field, matching keys as protoyaml does: by JSON
// name, then by proto name. Well-known types keep their own YAML forms and are not descended into.
func unknownFields(node *yaml.Node, descriptor protoreflect.MessageDescriptor, prefix string, strictMessages []protoreflect.FullName, strict, warn bool) []unknownField {
	if node.Kind == yaml.DocumentNode {
		if len(node.Content) == 0 {
			return nil
		}
		return unknownFields(node.Content[0], descriptor, prefix, strictMessages, strict, warn)
	}
	if node.Kind != yaml.MappingNode || descriptor.FullName().Parent() == "google.protobuf" {
		return nil
	}
	strict = strict || slices.Contains(strictMessages, descriptor.FullName())
	var unknown []unknownField
	for i := 0; i+1 < len(node.Content); i += 2 {
		key, value := node.Content[i].Value, node.Content[i+1]
		field := descriptor.Fields().ByJSONName(key)
		if field == nil {
			field = descriptor.Fields().ByTextName(key)
		}
		path := prefix + key
		switch {
		case field == nil:
			if warn || strict {
				unknown = append(unknown, unknownField{path: path, strict: strict})
			}
		case field.IsMap():
			if child := field.MapValue().Message(); child != nil && (strict || len(strictMessages) > 0) && value.Kind == yaml.MappingNode {
				for j := 0; j+1 < len(value.Content); j += 2 {
					unknown = append(unknown, unknownFields(value.Content[j+1], child, path+"."+value.Content[j].Value+".", strictMessages, strict, false)...)
				}
			}
		case field.Message() == nil:
		case field.IsList() && value.Kind == yaml.SequenceNode:
			for index, item := range value.Content {
				unknown = append(unknown, unknownFields(item, field.Message(), path+"."+strconv.Itoa(index)+".", strictMessages, strict, warn)...)
			}
		default:
			unknown = append(unknown, unknownFields(value, field.Message(), path+".", strictMessages, strict, warn)...)
		}
	}
	return unknown
}

type unknownField struct {
	path   string
	strict bool
}

// nullString is the dotted path of the first string set to YAML null, or "". protoyaml would decode it as the text
// "null"; JSON values (`google.protobuf.Struct`) keep their nulls.
func nullString(node *yaml.Node, descriptor protoreflect.MessageDescriptor, prefix string) string {
	if node.Kind == yaml.DocumentNode {
		if len(node.Content) == 0 {
			return ""
		}
		return nullString(node.Content[0], descriptor, prefix)
	}
	if node.Kind != yaml.MappingNode || descriptor.FullName().Parent() == "google.protobuf" {
		return ""
	}
	for i := 0; i+1 < len(node.Content); i += 2 {
		key, value := node.Content[i].Value, node.Content[i+1]
		field := descriptor.Fields().ByJSONName(key)
		if field == nil {
			field = descriptor.Fields().ByTextName(key)
		}
		path := prefix + key
		switch {
		case field == nil:
		case field.IsMap() && value.Kind == yaml.MappingNode:
			for j := 0; j+1 < len(value.Content); j += 2 {
				if null := nullValue(value.Content[j+1], field.MapValue(), path+"."+value.Content[j].Value); null != "" {
					return null
				}
			}
		case field.IsList() && value.Kind == yaml.SequenceNode:
			for index, item := range value.Content {
				if null := nullValue(item, field, path+"."+strconv.Itoa(index)); null != "" {
					return null
				}
			}
		case !field.IsMap() && !field.IsList():
			if null := nullValue(value, field, path); null != "" {
				return null
			}
		}
	}
	return ""
}

// nullValue checks one value of field, which is a singular field, a list element or a map value.
func nullValue(node *yaml.Node, field protoreflect.FieldDescriptor, path string) string {
	switch field.Kind() {
	case protoreflect.StringKind, protoreflect.BytesKind:
		if node.Kind == yaml.ScalarNode && node.Tag == "!!null" {
			return path
		}
	case protoreflect.MessageKind, protoreflect.GroupKind:
		return nullString(node, field.Message(), path+".")
	}
	return ""
}

// Redact names the failed loading stage without input or file details, for services whose settings errors must not
// echo values.
func Redact(service string, err error) error {
	var pathError *os.PathError
	switch {
	case errors.As(err, &pathError):
		return fmt.Errorf("could not read %s settings file", service)
	case errors.Is(err, ErrInvalidYAML):
		return fmt.Errorf("could not decode %s settings file", service)
	case errors.Is(err, ErrMultipleDocuments):
		return fmt.Errorf("%s settings file must contain one YAML document", service)
	default:
		return fmt.Errorf("invalid %s settings", service)
	}
}
