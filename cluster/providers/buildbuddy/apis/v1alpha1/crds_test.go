package v1alpha1_test

import (
	"testing"

	"github.com/agentydragon/ducktape/cluster/providers/crdtest"
)

func TestAPIKeyCapabilities(t *testing.T) {
	c := crdtest.Start(t).Client
	create := func(name string, capabilities ...any) error {
		key := crdtest.Resource("buildbuddy.m.allegedly.works/v1alpha1", "APIKey", name, map[string]any{
			"groupID": "test", "label": name, "capabilities": capabilities,
		})
		return c.Create(t.Context(), key)
	}
	if err := create("valid", "CACHE_WRITE", "CAS_WRITE"); err != nil {
		t.Fatal(err)
	}
	crdtest.RequireInvalid(t, create("duplicate", "CAS_WRITE", "CAS_WRITE"))
}
