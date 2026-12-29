package grants

import (
	"errors"
	"fmt"
	"regexp"
	"slices"

	"google.golang.org/protobuf/types/known/structpb"

	pb "github.com/agentydragon/ducktape/agentplane/policy/api/resourcev1"
	"google.golang.org/protobuf/proto"
)

var (
	actionKey  = regexp.MustCompile("^[a-z][a-z0-9_-]{0,199}$")
	actionName = regexp.MustCompile("^[A-Za-z][A-Za-z0-9_-]{0,199}$")
)

// CheckAction requires a typed evaluator on all live grants.
func CheckAction(in *pb.ActionPolicy) error {
	if in.GetEvaluator() == nil {
		return errors.New("missing auto-approval evaluator")
	}
	if len(in.ProtoReflect().GetUnknown()) != 0 {
		return errors.New("unknown auto-approval constraints")
	}
	var actions map[string][]string
	if in.GetCallerIdentity() != nil {
		if len(in.Actions) != 0 || len(in.ActionsV2) != 0 || in.ExecutionProfileId != nil || !proto.Equal(in.GetCallerIdentity(), &pb.ActionPolicy_CallerIdentityMode{}) {
			return errors.New("caller_identity accepts no constraints")
		}
	} else {
		var err error
		actions, err = EffectiveActionNames(in)
		if err != nil {
			return err
		}
	}
	switch {
	case in.GetCallerIdentity() != nil:
	case len(actions) == 0:
		return errors.New("actions lists no ActionGroup")
	case in.GetExactActions() != nil, in.GetArgumentSchema() != nil, in.GetGithubPublicRepository() != nil:
	case in.GetGithubRepository().GetOwner() != "" && in.GetGithubRepository().GetRepository() != "":
	case len(in.GetHomeAssistantEntityControl().GetEntities()) != 0, len(in.GetHomeAssistantEntityControl().GetEntitiesV2()) != 0:
	default:
		return errors.New("missing auto-approval evaluator inputs")
	}
	if in.ExecutionProfileId != nil && !actionKey.MatchString(in.GetExecutionProfileId()) {
		return errors.New("executionProfileId: invalid profile ID")
	}
	for group, names := range actions {
		if !actionKey.MatchString(group) {
			return errors.New("actions: invalid group name")
		}
		if len(names) == 0 {
			return errors.New("actions: group lists no actions")
		}
		for _, name := range names {
			if !actionName.MatchString(name) {
				return errors.New("actions: invalid action name")
			}
		}
	}
	if control := in.GetHomeAssistantEntityControl(); control != nil {
		if len(control.ProtoReflect().GetUnknown()) != 0 {
			return errors.New("homeAssistantEntityControl: unknown fields")
		}
		entities, err := EffectiveEntityServices(control)
		if err != nil {
			return err
		}
		for _, services := range entities {
			if len(services) == 0 {
				return errors.New("homeAssistantEntityControl.entities: entity lists no services")
			}
		}
	}
	return nil
}

// EffectiveActionNames reads either stored representation. When a staged writer supplies both,
// it requires exact equality instead of merging the lists and broadening an approval.
func EffectiveActionNames(in *pb.ActionPolicy) (map[string][]string, error) {
	legacy := make(map[string][]string, len(in.GetActions()))
	for group, list := range in.GetActions() {
		names, err := legacyStrings(list, "actions: expected lists of strings")
		if err != nil {
			return nil, err
		}
		legacy[group] = names
	}
	typed := make(map[string][]string, len(in.GetActionsV2()))
	for group, list := range in.GetActionsV2() {
		if list == nil {
			typed[group] = nil
			continue
		}
		if len(list.ProtoReflect().GetUnknown()) != 0 {
			return nil, errors.New("actions: unknown typed action-name fields")
		}
		typed[group] = slices.Clone(list.GetNames())
	}
	return selectStringLists(legacy, typed, "actions")
}

// EffectiveEntityServices reads either stored representation with the same fail-closed dual-write rule.
func EffectiveEntityServices(in *pb.ActionPolicy_EntityControl) (map[string][]string, error) {
	legacy := make(map[string][]string, len(in.GetEntities()))
	for entity, list := range in.GetEntities() {
		services, err := legacyStrings(list, "homeAssistantEntityControl.entities: expected lists of strings")
		if err != nil {
			return nil, err
		}
		legacy[entity] = services
	}
	typed := make(map[string][]string, len(in.GetEntitiesV2()))
	for entity, list := range in.GetEntitiesV2() {
		if list == nil {
			typed[entity] = nil
			continue
		}
		if len(list.ProtoReflect().GetUnknown()) != 0 {
			return nil, errors.New("homeAssistantEntityControl.entities: unknown typed service fields")
		}
		typed[entity] = slices.Clone(list.GetServices())
	}
	return selectStringLists(legacy, typed, "homeAssistantEntityControl.entities")
}

func legacyStrings(list *structpb.ListValue, message string) ([]string, error) {
	values := list.GetValues()
	names := make([]string, len(values))
	for i, value := range values {
		name, ok := value.GetKind().(*structpb.Value_StringValue)
		if !ok {
			return nil, errors.New(message)
		}
		names[i] = name.StringValue
	}
	return names, nil
}

func selectStringLists(legacy, typed map[string][]string, field string) (map[string][]string, error) {
	if len(legacy) == 0 {
		return typed, nil
	}
	if len(typed) == 0 {
		return legacy, nil
	}
	if len(legacy) != len(typed) {
		return nil, fmt.Errorf("%s: legacy and typed lists differ", field)
	}
	for key, values := range legacy {
		if typedValues, ok := typed[key]; !ok || !slices.Equal(values, typedValues) {
			return nil, fmt.Errorf("%s: legacy and typed lists differ", field)
		}
	}
	return typed, nil
}

// CompleteActionLists fills only missing maps on a private, validated grant
// during the writer rollout. A disagreement must never broaden an approval.
func CompleteActionLists(in *pb.ActionPolicy) error {
	actions, err := EffectiveActionNames(in)
	if err != nil {
		return err
	}
	control := in.GetHomeAssistantEntityControl()
	entities, err := EffectiveEntityServices(control)
	if err != nil {
		return err
	}
	if len(actions) > 0 {
		if len(in.ActionsV2) == 0 {
			in.ActionsV2 = make(map[string]*pb.ActionNames, len(actions))
			for key, names := range actions {
				in.ActionsV2[key] = &pb.ActionNames{Names: names}
			}
		}
		if len(in.Actions) == 0 {
			in.Actions = legacyLists(actions)
		}
	}
	if len(entities) > 0 {
		if len(control.EntitiesV2) == 0 {
			control.EntitiesV2 = make(map[string]*pb.EntityServices, len(entities))
			for key, services := range entities {
				control.EntitiesV2[key] = &pb.EntityServices{Services: services}
			}
		}
		if len(control.Entities) == 0 {
			control.Entities = legacyLists(entities)
		}
	}
	return nil
}

func legacyLists(lists map[string][]string) map[string]*structpb.ListValue {
	out := make(map[string]*structpb.ListValue, len(lists))
	for key, names := range lists {
		list := &structpb.ListValue{}
		for _, name := range names {
			list.Values = append(list.Values, structpb.NewStringValue(name))
		}
		out[key] = list
	}
	return out
}
