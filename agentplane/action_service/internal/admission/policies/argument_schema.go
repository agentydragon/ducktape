package policies

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/santhosh-tekuri/jsonschema/v6"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/types/known/structpb"

	"github.com/agentydragon/ducktape/agentplane/action_service/internal/admission/catalog"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/store"
	policyapi "github.com/agentydragon/ducktape/agentplane/policy/api/v1alpha1"
)

// ArgumentSchema matches a listed Action whose arguments satisfy a JSON Schema, with plain JSON Schema semantics: the
// schema says which properties are required and which may be absent, so `properties` alone never implies presence.
type ArgumentSchema struct {
	// Schema is the JSON Schema as the rule writes it.
	Schema   *structpb.Struct
	compiled *catalog.CompiledSchema
}

func (ArgumentSchema) Type() store.PolicyKind { return store.PolicyArgumentSchema }

// parseArgumentSchema compiles the schema as catalog.CompileSchema does.
func parseArgumentSchema(spec policyapi.ActionPolicy, patternBudget time.Duration) (ArgumentSchema, error) {
	if spec.Schema == nil {
		return ArgumentSchema{}, errors.New("an argument_schema policy needs a schema")
	}
	document, err := jsonschema.UnmarshalJSON(bytes.NewReader(spec.Schema.Raw))
	if err != nil {
		return ArgumentSchema{}, fmt.Errorf("schema is not JSON: %w", err)
	}
	compiled, err := catalog.CompileSchema(document, patternBudget)
	if err != nil {
		return ArgumentSchema{}, fmt.Errorf("schema is not a valid JSON Schema: %w", err)
	}
	written := &structpb.Struct{}
	if err := protojson.Unmarshal(spec.Schema.Raw, written); err != nil {
		return ArgumentSchema{}, fmt.Errorf("schema is not a JSON object: %w", err)
	}
	return ArgumentSchema{Schema: written, compiled: compiled}, nil
}

func (k ArgumentSchema) evaluate(ctx context.Context, action store.ActionIdentity, arguments map[string]any, _ *Visibility) Outcome {
	err := k.compiled.Validate(ctx, arguments)
	if err == nil {
		return Matched{Explanation: fmt.Sprintf("arguments of %s/%s satisfy the schema", action.Group, action.Name)}
	}
	if errors.Is(err, catalog.ErrPatternEvaluation) || ctx.Err() != nil {
		return Indeterminate{Reason: err.Error()}
	}
	reason := err.Error()
	if failed := (*jsonschema.ValidationError)(nil); errors.As(err, &failed) {
		reason = strings.Join(failures(failed), "; ")
	}
	return NotMatched{Reason: "arguments do not satisfy the schema: " + reason}
}

// failures is where and why the arguments fail, one entry per keyword that failed for its own reason.
func failures(failed *jsonschema.ValidationError) []string {
	if len(failed.Causes) == 0 {
		return []string{failed.Error()}
	}
	var leaves []string
	for _, cause := range failed.Causes {
		leaves = append(leaves, failures(cause)...)
	}
	return leaves
}
