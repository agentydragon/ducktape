package catalog

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/dlclark/regexp2/v2"
	"github.com/santhosh-tekuri/jsonschema/v6"

	"github.com/agentydragon/ducktape/agentplane/action_service/api/action_servicepb"
)

// schemaURL names a schema while it compiles. It is one document: nothing else resolves.
const schemaURL = "urn:agentplane:action-arguments-schema"

// ErrInvalidArguments is arguments that do not satisfy their Action's input schema. Why they do not is not kept: the
// validator's account of it can quote the arguments back.
var ErrInvalidArguments = errors.New("arguments do not match the advertised Action schema")

// annotatedFormats are the formats the library asserts in schemas of drafts before 2019-09. Python's
// jsonschema.validate, which admission calls there, asserts no format in any draft, so each is registered as an
// annotation. The library still asserts `regex`, which it does not look up.
var annotatedFormats = []string{
	"date", "date-time", "duration", "email", "hostname", "ipv4", "ipv6", "iri", "iri-reference", "json-pointer",
	"period", "relative-json-pointer", "semver", "time", "uri", "uri-reference", "uri-template", "uuid",
}

// ErrPatternEvaluation means a regular expression exceeded its budget or failed. The result is not a
// mismatch: a mismatch may be negated by `not`, select a branch, or ignore a patternProperties entry.
var ErrPatternEvaluation = errors.New("argument schema regular expression could not be evaluated")

type patternState struct {
	deadline time.Time
	failed   bool
}

// CompiledSchema keeps regexp evaluation errors associated with the right validation. jsonschema's Regexp interface
// exposes only a bool, so schemas with backtracking patterns serialize their validations while the adapter records any
// match error. Schemas without patterns validate concurrently.
type CompiledSchema struct {
	nativeCheck func(json.RawMessage) error
	schema      *jsonschema.Schema
	state       *patternState
	gate        chan struct{}
	// patternBudget bounds one validation's regex matches. Waiting for the gate is not part of it.
	patternBudget time.Duration
}

// GeneratedInput combines a closed tool schema and the RPC's native validation.
func GeneratedInput(description, title string, read bool, document json.RawMessage, budget time.Duration, check func(json.RawMessage) error) (ActionDefinition, error) {
	validation, compiled := inspectSchema(document, budget)
	if compiled == nil {
		return ActionDefinition{}, errUncompiledSchema
	}
	compiled.nativeCheck = check
	return ActionDefinition{Description: description, Title: &title, InputSchema: document, InputSchemaValidation: validation, Arguments: compiled, Annotations: &ToolAnnotations{ReadOnlyHint: &read, OpenWorldHint: new(false)}}, nil
}

// Validate rejects the whole validation when a regexp evaluation fails. Concurrent validations of a schema with
// patterns queue for its gate until ctx ends, which returns ctx's error; the pattern budget starts once the gate is
// held, so queueing behind other validations never spends it.
func (s *CompiledSchema) Validate(ctx context.Context, value any) error {
	if err := s.validateSchema(ctx, value); err != nil || s.nativeCheck == nil {
		return err
	}
	raw, err := json.Marshal(value)
	if err != nil {
		return ErrInvalidArguments
	}
	return s.nativeCheck(raw)
}

func (s *CompiledSchema) validateSchema(ctx context.Context, value any) error {
	if s.gate == nil {
		return s.schema.Validate(value)
	}
	select {
	case s.gate <- struct{}{}:
		defer func() { <-s.gate }()
	case <-ctx.Done():
		return ctx.Err()
	}
	s.state.failed = false
	s.state.deadline = time.Now().Add(s.patternBudget)
	err := s.schema.Validate(value)
	if s.state.failed {
		return ErrPatternEvaluation
	}
	return err
}

type boundedRegexp struct {
	re    *regexp2.Regexp
	state *patternState
}

func (r boundedRegexp) String() string { return r.re.String() }
func (r boundedRegexp) MatchString(value string) bool {
	if r.state.failed {
		return false
	}
	remaining := time.Until(r.state.deadline)
	if remaining <= 0 {
		r.state.failed = true
		return false
	}
	r.re.MatchTimeout = remaining
	matched, err := r.re.MatchString(value)
	if err != nil || time.Until(r.state.deadline) <= 0 {
		r.state.failed = true
		return false
	}
	return matched
}

// CompileSchema compiles document, a JSON Schema of an Action's arguments decoded as jsonschema.UnmarshalJSON decodes
// JSON. Patterns use Unicode-aware ECMAScript mode. A schema without `$schema` uses draft 2020-12. Only this
// document and the drafts' built-in metaschemas can be resolved. patternBudget bounds the regex matches of
// compiling it and of each later validation; it must be positive.
func CompileSchema(document any, patternBudget time.Duration) (*CompiledSchema, error) {
	if patternBudget <= 0 {
		return nil, fmt.Errorf("pattern budget %v must be positive", patternBudget)
	}
	state := &patternState{}
	// The engine also compiles `format: regex` values during validation. Those matchers are never used.
	compiling, hasPattern := true, false
	compiler := jsonschema.NewCompiler()
	compiler.UseRegexpEngine(func(expr string) (jsonschema.Regexp, error) {
		re, err := regexp2.Compile(expr, regexp2.ECMAScript|regexp2.Unicode)
		if err != nil {
			return nil, err
		}
		if compiling {
			hasPattern = true
		}
		return boundedRegexp{re: re, state: state}, nil
	})
	compiler.DefaultDraft(jsonschema.Draft2020)
	compiler.UseLoader(noDocuments{})
	for _, name := range annotatedFormats {
		compiler.RegisterFormat(&jsonschema.Format{Name: name, Validate: func(any) error { return nil }})
	}
	if err := compiler.AddResource(schemaURL, document); err != nil {
		return nil, err
	}
	state.deadline = time.Now().Add(patternBudget)
	schema, err := compiler.Compile(schemaURL)
	compiling = false
	if state.failed {
		return nil, ErrPatternEvaluation
	}
	if err != nil {
		return nil, err
	}
	var gate chan struct{}
	if hasPattern {
		gate = make(chan struct{}, 1)
	}
	return &CompiledSchema{schema: schema, state: state, gate: gate, patternBudget: patternBudget}, nil
}

// noDocuments loads no document a schema refers to; the library's default loader reads local files.
type noDocuments struct{}

func (noDocuments) Load(url string) (any, error) {
	return nil, fmt.Errorf("an arguments schema cannot refer to %s", url)
}

// CheckArguments checks arguments, decoded as jsonschema.UnmarshalJSON decodes JSON, against the Action's input
// schema. It returns nil when they satisfy it, ErrInvalidArguments when they do not, ErrPatternEvaluation when a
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
		if errors.Is(err, ErrPatternEvaluation) || ctx.Err() != nil {
			return err
		}
		return ErrInvalidArguments
	}
	return nil
}

// errUncompiledSchema is an enforced input schema that did not compile when its definition was built.
var errUncompiledSchema = errors.New("the input schema did not compile")

// inspectSchema reports enforcement only after the schema compiles, returning the compiled schema with it; failure
// is unknown for configured Actions.
func inspectSchema(raw json.RawMessage, patternBudget time.Duration) (*action_servicepb.InputSchemaValidation, *CompiledSchema) {
	document, err := jsonschema.UnmarshalJSON(bytes.NewReader(raw))
	if err != nil {
		return nil, nil
	}
	compiled, err := CompileSchema(document, patternBudget)
	if err != nil {
		return nil, nil
	}
	return &action_servicepb.InputSchemaValidation{Status: action_servicepb.InputSchemaValidationStatus_INPUT_SCHEMA_VALIDATION_STATUS_ENFORCED}, compiled
}

// DecodeArguments reads arguments into args once they satisfy schema. It returns ErrInvalidArguments for malformed
// or mismatched arguments, ErrPatternEvaluation when a pattern cannot be evaluated, and ctx's error when ctx ends
// while waiting.
func DecodeArguments(ctx context.Context, schema *CompiledSchema, arguments json.RawMessage, args any) error {
	value, err := jsonschema.UnmarshalJSON(bytes.NewReader(arguments))
	if err == nil {
		err = schema.validateSchema(ctx, value)
	}
	if err == nil && args != nil {
		err = json.Unmarshal(arguments, args)
	}
	if errors.Is(err, ErrPatternEvaluation) || (err != nil && ctx.Err() != nil) {
		return err
	}
	if err != nil {
		return ErrInvalidArguments
	}
	return nil
}
