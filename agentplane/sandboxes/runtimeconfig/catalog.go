// Package runtimeconfig owns the deployment-published runtime facts shared by
// the app and existing-environment discovery.
package runtimeconfig

import (
	"fmt"
	"slices"
	"strings"

	"github.com/agentydragon/ducktape/agentplane/sandboxes/runtimeconfig/catalogconfig"
	"google.golang.org/protobuf/types/known/structpb"
)

type Provenance string

const ProvenanceDeploymentConfig Provenance = "DEPLOYMENT_CONFIG"

// ModelCatalog is the deployment's configured model and harness offer set.
type ModelCatalog struct {
	Models    []ModelOption       `mapstructure:"models" json:"models"`
	Harnesses map[string][]string `mapstructure:"harnesses" json:"harnesses"`
}

// NormalizeHarnessNames restores canonical harness identifiers after generic map decoders fold
// their keys. The discovery and app APIs expose the uppercase enum names configured by cdk8s.
func (c *ModelCatalog) NormalizeHarnessNames() {
	normalized := make(map[string][]string, len(c.Harnesses))
	for harness, models := range c.Harnesses {
		normalized[strings.ToUpper(harness)] = models
	}
	c.Harnesses = normalized
}

type ModelOption struct {
	Model                  string   `mapstructure:"model" json:"model"`
	DisplayName            string   `mapstructure:"display_name" json:"display_name"`
	ReasoningEfforts       []string `mapstructure:"reasoning_efforts" json:"reasoning_efforts"`
	DefaultReasoningEffort *string  `mapstructure:"default_reasoning_effort" json:"default_reasoning_effort,omitempty"`
}

// TemplateRuntimeConfig applies configured offers and path guidance only to
// the named template. A missing path is unavailable guidance.
type TemplateRuntimeConfig struct {
	WorkspaceRoot         string     `mapstructure:"workspace_root" json:"workspace_root"`
	WorkspaceProvenance   Provenance `mapstructure:"workspace_provenance" json:"workspace_provenance"`
	WorkspaceRootEnforced bool       `mapstructure:"workspace_root_enforced" json:"workspace_root_enforced"`
	CreatesMissingCWD     bool       `mapstructure:"creates_missing_cwd" json:"creates_missing_cwd"`
}

// Catalog is emitted by deployment config and read by the app and discovery
// service; it is not loaded from the app database.
//
// CLEANUP(added 2026-12-16): Drop the struct tags and NormalizeHarnessNames once the app decodes its settings file
// through a config.proto (agentplane/protosettings); CatalogFromConfig is then the only source.
type Catalog struct {
	Models    ModelCatalog                     `mapstructure:"models" json:"models"`
	Templates map[string]TemplateRuntimeConfig `mapstructure:"templates" json:"templates"`
}

// CatalogFromConfig is the runtime form of a `runtime_catalog` settings block; absent is the empty catalog. It checks
// the harness lists, which protovalidate-py cannot (it has no ListValue-to-list conversion): each names models.
func CatalogFromConfig(settings *catalogconfig.Catalog) (Catalog, error) {
	if settings == nil {
		return Catalog{}, nil
	}
	catalog := Catalog{Models: ModelCatalog{Harnesses: map[string][]string{}}, Templates: map[string]TemplateRuntimeConfig{}}
	for _, option := range settings.GetModels().GetModels() {
		catalog.Models.Models = append(catalog.Models.Models, ModelOption{
			Model: option.GetModel(), DisplayName: option.GetDisplayName(), ReasoningEfforts: option.GetReasoningEfforts(),
			DefaultReasoningEffort: option.DefaultReasoningEffort,
		})
	}
	for harness, list := range settings.GetModels().GetHarnesses() {
		models := []string{}
		for _, value := range list.GetValues() {
			model, ok := value.GetKind().(*structpb.Value_StringValue)
			if !ok {
				return Catalog{}, fmt.Errorf("runtime_catalog harness %s lists a non-string model", harness)
			}
			if !slices.ContainsFunc(catalog.Models.Models, func(option ModelOption) bool { return option.Model == model.StringValue }) {
				return Catalog{}, fmt.Errorf("runtime_catalog harness %s references unknown model %q", harness, model.StringValue)
			}
			models = append(models, model.StringValue)
		}
		catalog.Models.Harnesses[harness] = models
	}
	for name, template := range settings.GetTemplates() {
		catalog.Templates[name] = TemplateRuntimeConfig{
			WorkspaceRoot: template.GetWorkspaceRoot(), WorkspaceProvenance: Provenance(template.GetWorkspaceProvenance()),
			WorkspaceRootEnforced: template.GetWorkspaceRootEnforced(), CreatesMissingCWD: template.GetCreatesMissingCwd(),
		}
	}
	return catalog, nil
}
