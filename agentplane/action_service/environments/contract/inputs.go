// Package contract defines the reviewed Actions on existing Environments.
package contract

import (
	"time"

	"github.com/agentydragon/ducktape/agentplane/action_service/internal/admission/catalog"
)

const (
	GroupEnvironments = "environments"

	ActionGetEnvironment    = "get"
	ActionResumeEnvironment = "resume"
)

type TargetRef struct {
	Name string `json:"name,omitempty" jsonschema:"minLength=1,maxLength=253"`
	UID  string `json:"uid" jsonschema_description:"The exact Environment UID returned by environments__list or environments__get." jsonschema:"minLength=1"`
}

type GetEnvironmentArgs struct {
	Target TargetRef `json:"target"`
}

type ResumeEnvironmentArgs struct {
	Target      TargetRef `json:"target"`
	ResumeToken string    `json:"resume_token" jsonschema_description:"Opaque precondition returned by a fresh environments__get for this exact Sandbox UID and wake generation. Copy it without modification." jsonschema:"minLength=1,maxLength=2048"`
}

type Inputs struct {
	GetEnvironment    catalog.Input[GetEnvironmentArgs]
	ResumeEnvironment catalog.Input[ResumeEnvironmentArgs]
}

// patternBudget bounds each input schema's regex matches, as catalog.CompileSchema takes it.
func NewInputs(patternBudget time.Duration) (Inputs, error) {
	var inputs Inputs
	var err error
	if inputs.GetEnvironment, err = catalog.NewServiceInput[GetEnvironmentArgs](patternBudget, ActionGetEnvironment,
		"Refresh one exact Environment and its current Session configuration. Use the UID from `environments__list`; a same-name replacement is a different target. Environment Service checks access for the selected authority. A not-found reply can mean the target is absent, replaced, or outside that authority’s visibility.",
		"Get environment", &catalog.ToolAnnotations{ReadOnlyHint: new(true), OpenWorldHint: new(false)}); err != nil {
		return Inputs{}, err
	}
	if inputs.ResumeEnvironment, err = catalog.NewServiceInput[ResumeEnvironmentArgs](patternBudget, ActionResumeEnvironment,
		"Request resume of one exact Environment. Environment Service checks current lifecycle authority for the selected profile. Copy the target UID and opaque `resume_token` from a fresh `environments__get`; the token binds this request to the observed Sandbox UID and wake generation. The backend rechecks current policy and state. `RESUME_OUTCOME_REQUESTED` means desired running state was accepted, not that the environment is ready or that prior commands ran. Read the target again with `environments__get` before issuing new work. If the reply is uncertain, refresh the same target and use only a fresh descriptor's token for another explicit request; never replay earlier task input or invent a generation.",
		"Resume environment", &catalog.ToolAnnotations{ReadOnlyHint: new(false), DestructiveHint: new(false), IdempotentHint: new(true)}); err != nil {
		return Inputs{}, err
	}
	return inputs, nil
}

func (inputs Inputs) EnvironmentActions() map[string]catalog.ActionDefinition {
	return map[string]catalog.ActionDefinition{
		inputs.GetEnvironment.Name():    inputs.GetEnvironment.Definition(),
		inputs.ResumeEnvironment.Name(): inputs.ResumeEnvironment.Definition(),
	}
}
