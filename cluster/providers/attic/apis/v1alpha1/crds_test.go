package v1alpha1_test

import (
	"testing"

	"github.com/agentydragon/ducktape/cluster/providers/crdtest"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

func TestCacheAdmission(t *testing.T) {
	c := crdtest.Start(t).Client
	const apiVersion = "attic.m.allegedly.works/v1alpha1"
	const key = "cache.nixos.org-1"
	cache := func(name string, upstream ...any) client.Object {
		return crdtest.Resource(apiVersion, "Cache", name, map[string]any{
			"priority": int64(41), "storeDir": "/nix/store", "upstreamCacheKeyNames": upstream,
		})
	}
	crdtest.RequireInvalid(t, c.Create(t.Context(), cache("duplicate", key, key)))
	valid := cache("valid", key)
	if err := c.Create(t.Context(), valid); err != nil {
		t.Fatal(err)
	}
	patch := client.RawPatch(types.JSONPatchType, []byte(`[{"op":"replace","path":"/spec/forProvider/storeDir","value":"/other/store"}]`))
	crdtest.RequireInvalid(t, c.Patch(t.Context(), valid, patch))
}
