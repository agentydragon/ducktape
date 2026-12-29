package controller

import (
	"context"
	"testing"
	"testing/synctest"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/environmentapi"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/recordstore"
	"k8s.io/client-go/util/workqueue"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"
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

type templateNotices struct {
	testTemplates
	changed   func(string)
	reconnect chan struct{}
	stopped   bool
}

func (t *templateNotices) SubscribeTemplateNames(changed func(string)) (<-chan struct{}, func(), error) {
	t.changed = changed
	return t.reconnect, func() { t.stopped = true }, nil
}

type templateRows struct{}

func (templateRows) ListPage(_ context.Context, namespace, _ string, _ int64) ([]environmentapi.Environment, string, error) {
	var records []environmentapi.Environment
	for _, name := range []string{"first", "second"} {
		var environment environmentapi.Environment
		environment.Namespace, environment.Name, environment.Spec.Template = namespace, name, name+"-template"
		records = append(records, environment)
	}
	return records, "", nil
}

func TestTemplateChangesQueueMatchingKeysAndResyncAfterGaps(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		notices := &templateNotices{reconnect: make(chan struct{})}
		queue := workqueue.NewTypedRateLimitingQueue(workqueue.DefaultTypedControllerRateLimiter[reconcile.Request]())
		defer queue.ShutDown()
		if err := templateChanges(notices, templateRows{}, "placement").Start(ctx, queue); err != nil {
			t.Fatal(err)
		}
		check := func(names ...string) {
			t.Helper()
			synctest.Wait()
			if queue.Len() != len(names) {
				t.Fatalf("queued %d keys, want %v", queue.Len(), names)
			}
			for _, name := range names {
				req, _ := queue.Get()
				queue.Done(req)
				if req.Namespace != "placement" || req.Name != name {
					t.Fatalf("queued %v, want placement/%s", req, name)
				}
			}
		}
		check("first", "second")
		notices.changed("second-template")
		check("second")
		notices.changed("other")
		check()
		notices.reconnect <- struct{}{}
		check("first", "second")
		cancel()
		synctest.Wait()
		if !notices.stopped {
			t.Fatal("template subscription left open")
		}
	})
}
