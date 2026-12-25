package sandboxcontroller

import (
	"context"
	"maps"
	"slices"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/recordstore"
)

// testTemplates is the template store of a test's controller: no notices, and each read a copy, as from the database.
type testTemplates map[string]recordstore.Template

func (s testTemplates) TemplateByUID(_ context.Context, uid string) (recordstore.Template, error) {
	for _, template := range s {
		if template.UID.String() == uid {
			template.Spec = *template.Spec.DeepCopy()
			return template, nil
		}
	}
	return recordstore.Template{}, recordstore.ErrTemplateNotFound
}

func (s testTemplates) TemplateNames(context.Context) ([]string, error) {
	return slices.Sorted(maps.Keys(s)), nil
}

func (testTemplates) SubscribeTemplateNames(func(string)) (<-chan struct{}, func(), error) {
	return nil, func() {}, nil
}

// hookedTemplates runs beforeRead ahead of each template read.
type hookedTemplates struct {
	testTemplates
	beforeRead func()
}

func (s hookedTemplates) TemplateByUID(ctx context.Context, uid string) (recordstore.Template, error) {
	s.beforeRead()
	return s.testTemplates.TemplateByUID(ctx, uid)
}
