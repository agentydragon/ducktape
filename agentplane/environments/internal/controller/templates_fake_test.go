package sandboxcontroller

import (
	"context"
	"maps"
	"slices"

	"github.com/agentydragon/ducktape/agentplane/environments/internal/recordstore"
)

// testTemplates is the template store of a test's controller: no notices, and each read a copy, as from the database.
type testTemplates map[string]recordstore.Template

func (s testTemplates) Template(_ context.Context, name string) (recordstore.Template, error) {
	template, ok := s[name]
	if !ok {
		return recordstore.Template{}, recordstore.ErrTemplateNotFound
	}
	template.Spec = *template.Spec.DeepCopy()
	return template, nil
}

func (s testTemplates) TemplateNames(context.Context) ([]string, error) {
	return slices.Sorted(maps.Keys(s)), nil
}

func (testTemplates) SubscribeTemplateNames(func(string)) (<-chan struct{}, func(), error) {
	return nil, func() {}, nil
}

func (testTemplates) Generation() uint64 { return 0 }

// hookedTemplates runs beforeRead ahead of each template read.
type hookedTemplates struct {
	testTemplates
	beforeRead func()
}

func (s hookedTemplates) Template(ctx context.Context, name string) (recordstore.Template, error) {
	s.beforeRead()
	return s.testTemplates.Template(ctx, name)
}
