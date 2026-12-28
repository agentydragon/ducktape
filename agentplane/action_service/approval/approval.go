// Package approval compiles auto-approval constraints for policy writes and admission.
package approval

import (
	"bytes"
	"errors"
	"fmt"
	"regexp"
	"time"

	"github.com/santhosh-tekuri/jsonschema/v6"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/types/known/structpb"
	"k8s.io/apimachinery/pkg/util/sets"

	"github.com/agentydragon/ducktape/agentplane/action_service/internal/admission/catalog"
	resourcepb "github.com/agentydragon/ducktape/agentplane/policy/api/resourcev1"
	"github.com/agentydragon/ducktape/agentplane/policy/grants"
)

// Compiled holds the indexes and schema needed to evaluate a validated grant.
type Compiled struct {
	Actions  map[string]sets.Set[string]
	Entities map[string]sets.Set[string]
	Schema   *catalog.CompiledSchema
}

func Compile(spec *resourcepb.ActionPolicy, patternBudget time.Duration) (*Compiled, error) {
	if err := grants.CheckAction(spec); err != nil {
		return nil, err
	}
	c := &Compiled{Actions: make(map[string]sets.Set[string], len(spec.Actions))}
	for group, list := range spec.Actions {
		c.Actions[group] = names(list)
	}
	if schema := spec.GetArgumentSchema(); schema != nil {
		compiled, err := parseArgumentSchema(schema, patternBudget)
		if err != nil {
			return nil, err
		}
		c.Schema = compiled
	}
	if control := spec.GetHomeAssistantEntityControl(); control != nil {
		for group, n := range c.Actions {
			if !n.Equal(sets.New(serviceCallAction)) {
				return nil, fmt.Errorf("group %q: only %s is reviewed", group, serviceCallAction)
			}
		}
		c.Entities = make(map[string]sets.Set[string], len(control.Entities))
		for id, list := range control.Entities {
			if !entityIDPattern.MatchString(id) {
				return nil, errors.New("invalid Home Assistant entity ID")
			}
			services := names(list)
			for service := range services {
				if !servicePattern.MatchString(service) {
					return nil, errors.New("invalid Home Assistant service name")
				}
			}
			c.Entities[id] = services
		}
	}
	return c, nil
}

// CheckAction has checked every element's type.
func names(list *structpb.ListValue) sets.Set[string] {
	result := sets.New[string]()
	for _, v := range list.Values {
		result.Insert(v.GetStringValue())
	}
	return result
}

// serviceCallAction is the upstream Home Assistant MCP server's one write tool. Listing it under exact_actions would
// grant every service on every entity, `lock.unlock` and `homeassistant.restart` included.
const serviceCallAction = "ha_call_service"

var (
	// entityIDPattern is Home Assistant's identifier alphabet. A call's `entity_id` is matched against the configured
	// ids by exact string, so an id outside it, such as a comma-separated list, can never be configured as the one
	// entity a call is approved for.
	entityIDPattern = regexp.MustCompile(`^[a-z0-9_]+\.[a-z0-9_]+$`)
	servicePattern  = regexp.MustCompile(`^[a-z0-9_]+$`)
)

func parseArgumentSchema(schema *structpb.Struct, patternBudget time.Duration) (*catalog.CompiledSchema, error) {
	written, err := protojson.Marshal(schema)
	if err != nil {
		return nil, err
	}
	// The engine reads numbers as json.Number from its own decoder, so the schema goes through JSON.
	document, err := jsonschema.UnmarshalJSON(bytes.NewReader(written))
	if err != nil {
		return nil, err
	}
	compiled, err := catalog.CompileSchema(document, patternBudget)
	if err != nil {
		return nil, fmt.Errorf("schema is not a valid JSON Schema: %w", err)
	}
	return compiled, nil
}
