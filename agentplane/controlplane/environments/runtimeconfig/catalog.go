// Package runtimeconfig owns the deployment-published runtime facts shared by
// the app and existing-environment discovery.
package runtimeconfig

import (
	"fmt"
	"slices"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/runtimeconfig/catalogconfig"
	"google.golang.org/protobuf/types/known/structpb"
)

type Provenance string

const ProvenanceDeploymentConfig Provenance = "DEPLOYMENT_CONFIG"

// ModelCatalog is the deployment's configured model and harness offer set.
type ModelCatalog struct {
	Models    []ModelOption
	Harnesses map[string][]string
}

type ModelOption struct {
	Model                  string
	DisplayName            string
	ReasoningEfforts       []string
	DefaultReasoningEffort *string
}

// TemplateRuntimeConfig applies configured offers and path guidance only to
// the named template. A missing path is unavailable guidance.
type TemplateRuntimeConfig struct {
	WorkspaceRoot         string
	WorkspaceProvenance   Provenance
	WorkspaceRootEnforced bool
	CreatesMissingCWD     bool
}

// Catalog is emitted by deployment config and read by the app and discovery
// service; it is not loaded from the app database.
type Catalog struct {
	Models    ModelCatalog
	Templates map[string]TemplateRuntimeConfig
	// KubernetesPod applies to Environments created from a Pod spec; nil is unavailable guidance.
	KubernetesPod *TemplateRuntimeConfig
}

// CatalogFromConfig is the runtime form of a `runtime_catalog` settings block; absent is the empty catalog.
func CatalogFromConfig(settings *catalogconfig.Catalog) (Catalog, error) {
	if settings == nil {
		return Catalog{}, nil
	}
	models, err := ModelCatalogFromConfig(settings.GetModels())
	if err != nil {
		return Catalog{}, fmt.Errorf("runtime_catalog: %w", err)
	}
	catalog := Catalog{Models: models, Templates: map[string]TemplateRuntimeConfig{}}
	for name, template := range settings.GetTemplates() {
		catalog.Templates[name] = templateRuntimeConfig(template)
	}
	if settings.GetKubernetesPod() != nil {
		pod := templateRuntimeConfig(settings.GetKubernetesPod())
		catalog.KubernetesPod = &pod
	}
	return catalog, nil
}

func templateRuntimeConfig(settings *catalogconfig.TemplateRuntimeConfig) TemplateRuntimeConfig {
	return TemplateRuntimeConfig{
		WorkspaceRoot: settings.GetWorkspaceRoot(), WorkspaceProvenance: Provenance(settings.GetWorkspaceProvenance()),
		WorkspaceRootEnforced: settings.GetWorkspaceRootEnforced(), CreatesMissingCWD: settings.GetCreatesMissingCwd(),
	}
}

// ModelCatalogFromConfig is the runtime form of a `ModelCatalog` settings block. It checks the harness lists, which
// protovalidate-py cannot (it has no ListValue-to-list conversion): each names configured models.
func ModelCatalogFromConfig(settings *catalogconfig.ModelCatalog) (ModelCatalog, error) {
	catalog := ModelCatalog{Harnesses: map[string][]string{}}
	for _, option := range settings.GetModels() {
		catalog.Models = append(catalog.Models, ModelOption{
			Model: option.GetModel(), DisplayName: option.GetDisplayName(), ReasoningEfforts: option.GetReasoningEfforts(),
			DefaultReasoningEffort: option.DefaultReasoningEffort,
		})
	}
	for harness, list := range settings.GetHarnesses() {
		models := []string{}
		for _, value := range list.GetValues() {
			model, ok := value.GetKind().(*structpb.Value_StringValue)
			if !ok {
				return ModelCatalog{}, fmt.Errorf("harness %s lists a non-string model", harness)
			}
			if !slices.ContainsFunc(catalog.Models, func(option ModelOption) bool { return option.Model == model.StringValue }) {
				return ModelCatalog{}, fmt.Errorf("harness %s references unknown model %q", harness, model.StringValue)
			}
			models = append(models, model.StringValue)
		}
		catalog.Harnesses[harness] = models
	}
	return catalog, nil
}
