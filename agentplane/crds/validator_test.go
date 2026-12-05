package crds

import (
	"slices"
	"testing"
	"time"

	sandboxapi "github.com/agentydragon/ducktape/agentplane/sandboxes/api"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
)

func sandbox(mutate func(*sandboxapi.Sandbox)) *sandboxapi.Sandbox {
	s := &sandboxapi.Sandbox{
		TypeMeta:   metav1.TypeMeta{APIVersion: sandboxapi.GroupVersion.String(), Kind: sandboxapi.SandboxKind},
		ObjectMeta: metav1.ObjectMeta{Namespace: "test-sandboxes", Name: "test-box"},
		Spec:       sandboxapi.SandboxSpec{Template: "test-template", Running: true},
	}
	mutate(s)
	return s
}

func running(s *sandboxapi.Sandbox) { s.Status.OperatingMode = sandboxapi.OperatingModeRunning }

func stopped(s *sandboxapi.Sandbox) {
	s.Status.OperatingMode = sandboxapi.OperatingModeSuspended
	s.Status.StopStage = sandboxapi.StopStageStopped
}

func withIdentity(name string) func(*sandboxapi.Sandbox) {
	return func(s *sandboxapi.Sandbox) { s.Spec.Identity = &sandboxapi.IdentityRef{Name: name} }
}

func both(mutations ...func(*sandboxapi.Sandbox)) func(*sandboxapi.Sandbox) {
	return func(s *sandboxapi.Sandbox) {
		for _, mutate := range mutations {
			mutate(s)
		}
	}
}

func TestSandboxValidatorAppliesTheCRDsSchemaAndRules(t *testing.T) {
	validator, err := SandboxValidator(sandboxapi.GroupVersion.Version)
	if err != nil {
		t.Fatal(err)
	}
	shortIdle := func(s *sandboxapi.Sandbox) { s.Spec.IdleSuspendAfter = &metav1.Duration{Duration: 30 * time.Second} }
	labelled := func(s *sandboxapi.Sandbox) { s.Labels = map[string]string{"test.example/label": "x"} }
	for _, test := range []struct {
		name string
		obj  runtime.Object
		old  runtime.Object
		// fields are the paths of the expected errors; none means the object is valid.
		fields []string
	}{
		{name: "valid create", obj: sandbox(running)},
		{name: "schema: empty template", obj: sandbox(func(s *sandboxapi.Sandbox) { s.Spec.Template = "" }), fields: []string{"spec.template"}},
		{name: "CEL: idle suspension under a minute", obj: sandbox(shortIdle), fields: []string{"spec.idleSuspendAfter"}},
		{
			// The rule sits on the whole object, so its error has no path.
			name:   "transition rule: identity changed while running",
			obj:    sandbox(both(running, withIdentity("test-identity-b"))),
			old:    sandbox(both(running, withIdentity("test-identity-a"))),
			fields: []string{"<nil>"},
		},
		{
			name: "transition rule: identity changed while stopped",
			obj:  sandbox(both(stopped, withIdentity("test-identity-b"))),
			old:  sandbox(both(stopped, withIdentity("test-identity-a"))),
		},
		{name: "ratcheting: an update keeps an old invalid value", obj: sandbox(both(shortIdle, labelled)), old: sandbox(shortIdle)},
	} {
		t.Run(test.name, func(t *testing.T) {
			errs, err := validator.Validate(t.Context(), test.obj, test.old)
			if err != nil {
				t.Fatal(err)
			}
			var fields []string
			for _, e := range errs {
				fields = append(fields, e.Field)
			}
			if !slices.Equal(fields, test.fields) {
				t.Fatalf("errors %v, want errors at %v", errs, test.fields)
			}
		})
	}
	if _, err := SandboxValidator("v0-test"); err == nil {
		t.Fatal("a validator for a version the CRD lacks was built")
	}
}
