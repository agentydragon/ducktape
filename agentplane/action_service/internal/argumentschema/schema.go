// Package argumentschema compiles Action input schemas for both admission and approval rules.
package argumentschema

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/dlclark/regexp2/v2"
	"github.com/santhosh-tekuri/jsonschema/v6"
)

// schemaURL names a schema while it compiles. It is one document: nothing else resolves.
const schemaURL = "urn:agentplane:action-arguments-schema"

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

// Schema keeps regexp evaluation errors associated with the right validation. jsonschema's Regexp interface
// exposes only a bool, so schemas with backtracking patterns serialize their validations while the adapter records any
// match error. Schemas without patterns validate concurrently.
type Schema struct {
	schema *jsonschema.Schema
	state  *patternState
	gate   chan struct{}
	// patternBudget bounds one validation's regex matches. Waiting for the gate is not part of it.
	patternBudget time.Duration
}

// Validate rejects the whole validation when a regexp evaluation fails. Concurrent validations of a schema with
// patterns queue for its gate until ctx ends, which returns ctx's error; the pattern budget starts once the gate is
// held, so queueing behind other validations never spends it.
func (s *Schema) Validate(ctx context.Context, value any) error {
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

// Compile compiles document, a JSON Schema of an Action's arguments decoded as jsonschema.UnmarshalJSON decodes
// JSON. Patterns use Unicode-aware ECMAScript mode. A schema without `$schema` uses draft 2020-12. Only this
// document and the drafts' built-in metaschemas can be resolved. patternBudget bounds the regex matches of
// compiling it and of each later validation; it must be positive.
func Compile(document any, patternBudget time.Duration) (*Schema, error) {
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
	return &Schema{schema: schema, state: state, gate: gate, patternBudget: patternBudget}, nil
}

// noDocuments loads no document a schema refers to; the library's default loader reads local files.
type noDocuments struct{}

func (noDocuments) Load(url string) (any, error) {
	return nil, fmt.Errorf("an arguments schema cannot refer to %s", url)
}
