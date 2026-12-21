package controlplane

import (
	"testing"

	coordination "k8s.io/api/coordination/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

func TestWriterProtocolHandoff(t *testing.T) {
	c := fake.NewClientBuilder().Build()
	key := client.ObjectKey{Namespace: "test", Name: "agentplane-sandbox-writer"}
	old := coordination.Lease{}
	old.Namespace, old.Name = key.Namespace, key.Name
	holder := "legacy-process"
	old.Spec.HolderIdentity = &holder
	if err := c.Create(t.Context(), &old); err != nil {
		t.Fatal(err)
	}
	gate := writerGate{reader: c, writer: c, namespace: "test"}
	if gate.activate(t.Context()) == nil {
		t.Fatal("stole occupied legacy marker")
	}
	old.Spec.HolderIdentity = nil
	if err := c.Update(t.Context(), &old); err != nil {
		t.Fatal(err)
	}
	if err := gate.activate(t.Context()); err != nil {
		t.Fatal(err)
	}
	old.Spec.HolderIdentity = &holder
	if c.Update(t.Context(), &old) == nil {
		t.Fatal("legacy writer acquired stale marker")
	}
	if err := gate.activate(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := c.Get(t.Context(), key, &old); err != nil || old.Spec.HolderIdentity == nil || *old.Spec.HolderIdentity != scopedProtocol {
		t.Fatalf("legacy protocol not excluded: %v", err)
	}
}
