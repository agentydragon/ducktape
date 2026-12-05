// Package crds validates objects against the Agentplane custom resource definitions in manifests/ as the API server
// does: OpenAPI schema, list types, embedded object metadata and CEL rules, ratcheting on updates.
package crds

import (
	"bytes"
	"context"
	_ "embed"
	"fmt"

	"k8s.io/apiextensions-apiserver/pkg/apis/apiextensions"
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	structuralschema "k8s.io/apiextensions-apiserver/pkg/apiserver/schema"
	"k8s.io/apiextensions-apiserver/pkg/apiserver/schema/cel"
	"k8s.io/apiextensions-apiserver/pkg/apiserver/schema/cel/model"
	"k8s.io/apiextensions-apiserver/pkg/apiserver/schema/listtype"
	schemaobjectmeta "k8s.io/apiextensions-apiserver/pkg/apiserver/schema/objectmeta"
	apiservervalidation "k8s.io/apiextensions-apiserver/pkg/apiserver/validation"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/util/validation/field"
	"k8s.io/apimachinery/pkg/util/yaml"
	celconfig "k8s.io/apiserver/pkg/apis/cel"
	"k8s.io/apiserver/pkg/cel/common"
)

//go:embed manifests/crd-sandboxes.yaml
var sandboxCRD []byte

// Validator checks objects of one version of a custom resource definition.
type Validator struct {
	structural *structuralschema.Structural
	schema     apiservervalidation.SchemaValidator
	cel        *cel.Validator
}

// SandboxValidator checks Sandboxes of this version against the Sandbox CRD.
func SandboxValidator(version string) (*Validator, error) {
	return newValidator(sandboxCRD, version)
}

func newValidator(manifest []byte, version string) (*Validator, error) {
	var crd apiextensionsv1.CustomResourceDefinition
	if err := yaml.NewYAMLOrJSONDecoder(bytes.NewReader(manifest), len(manifest)).Decode(&crd); err != nil {
		return nil, fmt.Errorf("decode CRD: %w", err)
	}
	for _, served := range crd.Spec.Versions {
		if served.Name != version {
			continue
		}
		if served.Schema == nil {
			return nil, fmt.Errorf("CRD %s version %s has no schema", crd.Name, version)
		}
		var internal apiextensions.CustomResourceValidation
		if err := apiextensionsv1.Convert_v1_CustomResourceValidation_To_apiextensions_CustomResourceValidation(served.Schema, &internal, nil); err != nil {
			return nil, fmt.Errorf("convert CRD %s schema: %w", crd.Name, err)
		}
		structural, err := structuralschema.NewStructural(internal.OpenAPIV3Schema)
		if err != nil {
			return nil, fmt.Errorf("CRD %s schema is not structural: %w", crd.Name, err)
		}
		schema, _, err := apiservervalidation.NewSchemaValidator(internal.OpenAPIV3Schema)
		if err != nil {
			return nil, fmt.Errorf("CRD %s schema: %w", crd.Name, err)
		}
		return &Validator{structural: structural, schema: schema, cel: cel.NewValidator(structural, true, celconfig.PerCallLimit)}, nil
	}
	return nil, fmt.Errorf("CRD %s has no version %s", crd.Name, version)
}

// Validate checks obj as a create, or, with old, as an update from old: rules that compare with the old object apply,
// and a value an update leaves as it was passes even when the schema has since become stricter.
func (v *Validator) Validate(ctx context.Context, obj, old runtime.Object) (field.ErrorList, error) {
	content, err := runtime.DefaultUnstructuredConverter.ToUnstructured(obj)
	if err != nil {
		return nil, err
	}
	var errs field.ErrorList
	var celOptions []cel.Option
	var oldContent map[string]any
	if old == nil {
		errs = apiservervalidation.ValidateCustomResource(nil, content, v.schema)
	} else {
		if oldContent, err = runtime.DefaultUnstructuredConverter.ToUnstructured(old); err != nil {
			return nil, err
		}
		correlated := common.NewCorrelatedObject(content, oldContent, &model.Structural{Structural: v.structural})
		errs = apiservervalidation.ValidateCustomResourceUpdate(nil, content, oldContent, v.schema, apiservervalidation.WithRatcheting(correlated))
		celOptions = append(celOptions, cel.WithRatcheting(correlated))
	}
	errs = append(errs, schemaobjectmeta.Validate(ctx, nil, content, v.structural, false)...)
	errs = append(errs, listtype.ValidateListSetsAndMaps(nil, v.structural, content)...)
	if blocking(errs) {
		return append(errs, field.Invalid(nil, nil, "some validation rules were not checked because the object was invalid; correct the existing errors to complete validation")), nil
	}
	// A nil map in an interface is not a nil interface: a create has no old object.
	var oldObject any
	if oldContent != nil {
		oldObject = oldContent
	}
	celErrs, _ := v.cel.Validate(ctx, nil, v.structural, content, oldObject, celconfig.RuntimeCELCostBudget, celOptions...)
	return append(errs, celErrs...), nil
}

// blocking reports whether errs hold an error that keeps the API server from running CEL rules: a value of the wrong
// type, size or enum member, or a missing required one.
func blocking(errs field.ErrorList) bool {
	for _, err := range errs {
		switch err.Type {
		case field.ErrorTypeNotSupported, field.ErrorTypeRequired, field.ErrorTypeTooLong, field.ErrorTypeTooMany, field.ErrorTypeTypeInvalid:
			return true
		}
	}
	return false
}
