package controlplane

import (
	"context"
	"errors"
	"testing"

	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

func TestWriterHandoff(t *testing.T) {
	c := fake.NewClientBuilder().Build()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	current := "old"
	gate := func(id string) *writerGate {
		return &writerGate{reader: c, writer: c, namespace: "test", identity: id, leader: func(context.Context) error {
			if id != current {
				return errors.New("lost election")
			}
			return nil
		}}
	}
	old, next := gate("old"), gate("next")
	forbidden := func(context.Context) error { t.Fatal("overlapping or stale writer"); return nil }
	bg := context.Background()
	if err := old.run(ctx, func(pass context.Context) error {
		current = "next"
		cancel()
		if next.run(bg, forbidden) == nil {
			t.Fatal("successor admitted before drain")
		}
		return pass.Err()
	}); err != nil {
		t.Fatal(err)
	}
	if old.run(bg, forbidden) == nil {
		t.Fatal("stale writer admitted")
	}
	if err := next.run(bg, func(context.Context) error { return nil }); err != nil {
		t.Fatal(err)
	}
	if next.run(bg, func(context.Context) error { return context.DeadlineExceeded }) == nil {
		t.Fatal("lost timeout")
	}
	current = "replacement"
	if gate(current).run(bg, forbidden) == nil {
		t.Fatal("timeout released marker")
	}
}
