package catalog

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/agentydragon/ducktape/agentplane/action_service/api/action_servicepb"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/argumentschema"
	"github.com/santhosh-tekuri/jsonschema/v6"
)

// ErrInvalidArguments is arguments that do not satisfy their Action's input schema. Why they do not is not kept: the
// validator's account of it can quote the arguments back.
var ErrInvalidArguments = errors.New("arguments do not match the advertised Action schema")

// GeneratedInput compiles the tool schema emitted by protoc-gen-actions.
func GeneratedInput(description, title string, read bool, document json.RawMessage, budget time.Duration) (ActionDefinition, error) {
	validation, compiled := inspectSchema(document, budget)
	if compiled == nil {
		return ActionDefinition{}, errUncompiledSchema
	}
	return ActionDefinition{Description: description, Title: &title, InputSchema: document, InputSchemaValidation: validation, Arguments: compiled, Annotations: &ToolAnnotations{ReadOnlyHint: &read, OpenWorldHint: new(false)}}, nil
}

// CheckArguments checks arguments, decoded as jsonschema.UnmarshalJSON decodes JSON, against the Action's input
// schema. It returns nil when they satisfy it, ErrInvalidArguments when they do not, argumentschema.ErrPatternEvaluation when a
// pattern cannot be evaluated, ctx's error when ctx ends while waiting, and errUncompiledSchema when an enforced
// schema has no compiled Arguments.
func (a ActionDefinition) CheckArguments(ctx context.Context, arguments any) error {
	if a.InputSchemaValidation.GetStatus() == action_servicepb.InputSchemaValidationStatus_INPUT_SCHEMA_VALIDATION_STATUS_NOT_ENFORCED {
		return nil
	}
	if a.Arguments == nil {
		return errUncompiledSchema
	}
	if err := a.Arguments.Validate(ctx, arguments); err != nil {
		if errors.Is(err, argumentschema.ErrPatternEvaluation) || ctx.Err() != nil {
			return err
		}
		return ErrInvalidArguments
	}
	if a.ValidateRPC != nil {
		raw, err := json.Marshal(arguments)
		if err != nil {
			return ErrInvalidArguments
		}
		return a.ValidateRPC(raw)
	}
	return nil
}

// errUncompiledSchema is an enforced input schema that did not compile when its definition was built.
var errUncompiledSchema = errors.New("the input schema did not compile")

// inspectSchema reports enforcement only after the schema compiles, returning the compiled schema with it; failure
// is unknown for configured Actions.
func inspectSchema(raw json.RawMessage, patternBudget time.Duration) (*action_servicepb.InputSchemaValidation, *argumentschema.Schema) {
	document, err := jsonschema.UnmarshalJSON(bytes.NewReader(raw))
	if err != nil {
		return nil, nil
	}
	compiled, err := argumentschema.Compile(document, patternBudget)
	if err != nil {
		return nil, nil
	}
	return &action_servicepb.InputSchemaValidation{Status: action_servicepb.InputSchemaValidationStatus_INPUT_SCHEMA_VALIDATION_STATUS_ENFORCED}, compiled
}

// DecodeArguments reads arguments into args once they satisfy schema. It returns ErrInvalidArguments for malformed
// or mismatched arguments, argumentschema.ErrPatternEvaluation when a pattern cannot be evaluated, and ctx's error when ctx ends
// while waiting.
func DecodeArguments(ctx context.Context, schema *argumentschema.Schema, arguments json.RawMessage, args any) error {
	value, err := jsonschema.UnmarshalJSON(bytes.NewReader(arguments))
	if err == nil {
		err = schema.Validate(ctx, value)
	}
	if err == nil && args != nil {
		err = json.Unmarshal(arguments, args)
	}
	if errors.Is(err, argumentschema.ErrPatternEvaluation) || (err != nil && ctx.Err() != nil) {
		return err
	}
	if err != nil {
		return ErrInvalidArguments
	}
	return nil
}
