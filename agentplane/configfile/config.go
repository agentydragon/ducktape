// Package configfile decodes YAML settings files.
package configfile

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/go-viper/mapstructure/v2"
	"gopkg.in/yaml.v3"
)

var (
	ErrMultipleDocuments = errors.New("settings file must contain exactly one YAML document")
	ErrInvalidYAML       = errors.New("invalid YAML")
	ErrTrailingYAML      = errors.New("invalid YAML after the first document")
)

// MapstructureOptions preserves the few mapping differences used by existing services.
type MapstructureOptions struct {
	ExactFieldNames     bool
	WeaklyTypedInput    bool
	IgnoreUnknownFields bool
	// ForbiddenPaths rejects retired settings and runtime-only inputs even in permissive files.
	ForbiddenPaths []string
}

// DecodeMapstructureFile reads a settings file, decodes one YAML mapping and honors its unknown-field policy.
func DecodeMapstructureFile(path string, result any, options MapstructureOptions) (map[string]any, error) {
	contents, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return DecodeMapstructureYAML(contents, result, options)
}

// DecodeMapstructureYAML decodes one mapping and honors its unknown-field policy. The text hook also supports
// fields implementing encoding.TextUnmarshaler.
func DecodeMapstructureYAML(contents []byte, result any, options MapstructureOptions) (map[string]any, error) {
	decoder := yaml.NewDecoder(bytes.NewReader(contents))
	var settings map[string]any
	if err := decodeOne(decoder, &settings); err != nil {
		return nil, err
	}

	if err := DecodeMapstructure(settings, result, options); err != nil {
		return nil, err
	}
	return settings, nil
}

// DecodeMapstructure decodes a settings mapping after a caller has separated any specially decoded fields.
func DecodeMapstructure(settings map[string]any, result any, options MapstructureOptions) error {
	for _, path := range options.ForbiddenPaths {
		fields := settings
		parts := strings.Split(path, ".")
		for _, part := range parts[:len(parts)-1] {
			fields, _ = fields[part].(map[string]any)
		}
		if _, present := fields[parts[len(parts)-1]]; present {
			return fmt.Errorf("settings file must not set %s", path)
		}
	}
	decoderConfig := &mapstructure.DecoderConfig{
		Result: result, TagName: "mapstructure", ErrorUnused: !options.IgnoreUnknownFields,
		WeaklyTypedInput: options.WeaklyTypedInput,
		DecodeHook:       mapstructure.TextUnmarshallerHookFunc(),
	}
	if options.ExactFieldNames {
		decoderConfig.MatchName = func(mapKey, fieldName string) bool { return mapKey == fieldName }
	}
	mapDecoder, err := mapstructure.NewDecoder(decoderConfig)
	if err != nil {
		return err
	}
	return mapDecoder.Decode(settings)
}

// RedactMapstructureError names the failed loading stage without including input or file details.
func RedactMapstructureError(service string, err error) error {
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

// DecodeFile reads one YAML settings file, ignoring unknown fields and rejecting extra documents.
func DecodeFile(path string, result any) error {
	return decodeFile(path, result, false)
}

// DecodeKnownFieldsFile reads one YAML settings file, rejecting unknown fields and extra documents.
func DecodeKnownFieldsFile(path string, result any) error {
	return decodeFile(path, result, true)
}

func decodeFile(path string, result any, knownFields bool) error {
	contents, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	decoder := yaml.NewDecoder(bytes.NewReader(contents))
	decoder.KnownFields(knownFields)
	return decodeOne(decoder, result)
}

func decodeOne(decoder *yaml.Decoder, result any) error {
	if err := decoder.Decode(result); err != nil {
		return fmt.Errorf("%w: %w", ErrInvalidYAML, err)
	}
	var extra any
	if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) {
		if err != nil {
			return fmt.Errorf("%w: %w: %w", ErrInvalidYAML, ErrTrailingYAML, err)
		}
		return ErrMultipleDocuments
	}
	return nil
}
