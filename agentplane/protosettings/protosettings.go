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

// Load decodes path into message and checks the message's protovalidate rules. Errors carry path:line:col.
func Load(path string, message proto.Message) error {
	return decode(path, message, rules{})
}

// Decode reads path into message without checking its rules, for settings completed from another source first.
func Decode(path string, message proto.Message) error {
	return decode(path, message, nil)
}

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

func decode(path string, message proto.Message, validator protoyaml.Validator) error {
	contents, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	var document yaml.Node
	if err := one(contents, &document); err != nil {
		return err
	}
	for _, unknown := range unknownFields(&document, message.ProtoReflect().Descriptor(), "") {
		slog.Warn("ignoring unknown settings field", "path", path, "field", unknown)
	}
	options := protoyaml.UnmarshalOptions{Path: path, DiscardUnknown: true, Validator: validator}
	if err := options.Unmarshal(contents, message); err != nil {
		return fmt.Errorf("%w: %w", ErrInvalidSettings, err)
	}
	return nil
}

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
func unknownFields(node *yaml.Node, descriptor protoreflect.MessageDescriptor, prefix string) []string {
	if node.Kind == yaml.DocumentNode {
		if len(node.Content) == 0 {
			return nil
		}
		return unknownFields(node.Content[0], descriptor, prefix)
	}
	if node.Kind != yaml.MappingNode || descriptor.FullName().Parent() == "google.protobuf" {
		return nil
	}
	var unknown []string
	for i := 0; i+1 < len(node.Content); i += 2 {
		key, value := node.Content[i].Value, node.Content[i+1]
		field := descriptor.Fields().ByJSONName(key)
		if field == nil {
			field = descriptor.Fields().ByTextName(key)
		}
		path := prefix + key
		switch {
		case field == nil:
			unknown = append(unknown, path)
		case field.Message() == nil || field.IsMap():
		case field.IsList() && value.Kind == yaml.SequenceNode:
			for index, item := range value.Content {
				unknown = append(unknown, unknownFields(item, field.Message(), path+"."+strconv.Itoa(index)+".")...)
			}
		default:
			unknown = append(unknown, unknownFields(value, field.Message(), path+".")...)
		}
	}
	return unknown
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
