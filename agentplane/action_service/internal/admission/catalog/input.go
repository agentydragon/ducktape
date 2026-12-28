package catalog

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"time"

	"github.com/agentydragon/ducktape/agentplane/action_service/api/action_servicepb"
	"github.com/google/uuid"
	"github.com/invopop/jsonschema"
	// Both schema libraries use the package name jsonschema.
	validator "github.com/santhosh-tekuri/jsonschema/v6"
)

// InputOptions describes one built-in Action input. Configure receives a fresh reflected schema,
// so binding-specific constraints can be applied without changing another binding's contract.
// Title and Annotations are shared read-only metadata.
type InputOptions struct {
	Name        string
	Description string
	Title       *string
	Annotations *ToolAnnotations
	Configure   func(*jsonschema.Schema) error
	// Validate checks constraints beyond JSON Schema at admission and execution.
	Validate func(json.RawMessage) error
	// PatternBudget bounds the schema's regex matches, as CompileSchema takes it.
	PatternBudget time.Duration
}

// Input binds an Action's advertised schema and argument decoder to the same Go wire type.
// Construct it with NewInput; its zero value is not an Action.
type Input[T any] struct {
	name       string
	definition ActionDefinition
}

// NewServiceInput builds a titled RPC Action with a closed input schema.
func NewServiceInput[T any](patternBudget time.Duration, name, description, title string, annotations *ToolAnnotations) (Input[T], error) {
	input, err := NewInput[T](InputOptions{
		PatternBudget: patternBudget,
		Name:          name, Description: description, Title: new(title), Annotations: annotations,
	})
	if err != nil {
		return input, fmt.Errorf("%s input: %w", name, err)
	}
	return input, nil
}

// NewInput reflects T as a closed JSON object, applies binding constraints, and compiles the
// resulting self-contained schema with the same validator used for submitted Action arguments.
// A field with `json:",omitempty"` is optional; `jsonschema:"nullable"` independently permits
// explicit null. A pointer alone does neither.
func NewInput[T any](options InputOptions) (Input[T], error) {
	var empty Input[T]
	if !IsKey(options.Name) {
		return empty, fmt.Errorf("Action key %q is not a lowercase identifier of at most %d characters", options.Name, maxKeyLength)
	}
	if err := checkLength("description", options.Description, 1, 20_000); err != nil {
		return empty, err
	}
	typeOf := reflect.TypeOf((*T)(nil)).Elem()
	for typeOf.Kind() == reflect.Pointer {
		typeOf = typeOf.Elem()
	}
	if typeOf.Kind() != reflect.Struct {
		return empty, fmt.Errorf("Action %s input must be a struct", options.Name)
	}
	reflector := &jsonschema.Reflector{
		Anonymous: true, ExpandedStruct: true,
		Mapper: func(t reflect.Type) *jsonschema.Schema {
			if t == reflect.TypeFor[uuid.UUID]() {
				// The Action wire format accepts only lowercase, hyphenated UUIDs.
				return &jsonschema.Schema{Type: "string", Pattern: `^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`}
			}
			return nil
		},
	}
	schema := reflector.ReflectFromType(typeOf)
	if options.Configure != nil {
		if err := options.Configure(schema); err != nil {
			return empty, fmt.Errorf("Action %s input schema: %w", options.Name, err)
		}
	}
	document, err := json.Marshal(schema)
	if err != nil {
		return empty, fmt.Errorf("Action %s input schema: %w", options.Name, err)
	}
	parsed, err := validator.UnmarshalJSON(bytes.NewReader(document))
	if err != nil {
		return empty, fmt.Errorf("Action %s input schema: %w", options.Name, err)
	}
	compiled, err := CompileSchema(parsed, options.PatternBudget)
	if err != nil {
		return empty, fmt.Errorf("Action %s input schema: %w", options.Name, err)
	}
	return Input[T]{
		name: options.Name,
		definition: ActionDefinition{
			Description:           options.Description,
			InputSchema:           document,
			InputSchemaValidation: &action_servicepb.InputSchemaValidation{Status: action_servicepb.InputSchemaValidationStatus_INPUT_SCHEMA_VALIDATION_STATUS_ENFORCED},
			Arguments:             compiled,
			ValidateRPC:           options.Validate,
			Title:                 options.Title,
			Annotations:           options.Annotations,
		},
	}, nil
}

func (input Input[T]) Name() string { return input.name }

// Definition returns this input's read-only Action definition.
func (input Input[T]) Definition() ActionDefinition { return input.definition }

// Decode validates and decodes arguments into T. Malformed and mismatched arguments return ErrInvalidArguments;
// pattern evaluation failures return ErrPatternEvaluation; ctx ending while waiting returns ctx's error.
func (input Input[T]) Decode(ctx context.Context, arguments json.RawMessage) (T, error) {
	var value T
	if err := DecodeArguments(ctx, input.definition.Arguments, arguments, &value); err != nil {
		return value, err
	}
	if validate := input.definition.ValidateRPC; validate != nil {
		return value, validate(arguments)
	}
	return value, nil
}
