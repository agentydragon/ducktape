package sandboxcontroller

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	"github.com/agentydragon/ducktape/agentplane/policy/identitycache"
	sandboxapi "github.com/agentydragon/ducktape/agentplane/sandboxes/api"
	"github.com/agentydragon/ducktape/agentplane/testing/testscheme"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
	"sigs.k8s.io/controller-runtime/pkg/event"
)

// controllableView is an IdentityView whose contents and signal the test drives, with the contract of
// the PolicyService view: every change closes the channel Changed returned before it.
type controllableView struct {
	mu         sync.Mutex
	identities map[string]auth.Identity
	stale      bool
	changed    chan struct{}
	// asked counts Changed calls, so a test can wait until a source holds a signal.
	asked int
}

func newControllableView() *controllableView {
	return &controllableView{identities: map[string]auth.Identity{}, changed: make(chan struct{})}
}

func (v *controllableView) Lookup(name string) (auth.Identity, bool, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.stale {
		return auth.Identity{}, false, identitycache.ErrStale
	}
	identity, ok := v.identities[name]
	return identity, ok, nil
}

func (v *controllableView) Changed() <-chan struct{} {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.asked++
	return v.changed
}

func (v *controllableView) askedCount() int {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.asked
}

// setIdentity makes the view hold a live Identity.
func (v *controllableView) setIdentity(name, uid string) {
	v.change(func(identities map[string]auth.Identity) { identities[name] = auth.Identity{Name: name, UID: uid} })
}

// removeIdentity makes the view drop the Identity.
func (v *controllableView) removeIdentity(name string) {
	v.change(func(identities map[string]auth.Identity) { delete(identities, name) })
}

// setStale makes the view unable to vouch for any Identity, as when its watch has been down past the grace,
// or current again as when it resynced. Both signal, as the PolicyService view does.
func (v *controllableView) setStale(stale bool) {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.stale = stale
	close(v.changed)
	v.changed = make(chan struct{})
}

// change applies edit to the view, then signals.
func (v *controllableView) change(edit func(map[string]auth.Identity)) {
	v.mu.Lock()
	defer v.mu.Unlock()
	edit(v.identities)
	close(v.changed)
	v.changed = make(chan struct{})
}

func testSandboxes(t *testing.T, names ...string) client.Client {
	t.Helper()
	var objects []client.Object
	for _, name := range names {
		objects = append(objects, &sandboxapi.Sandbox{ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: name}})
	}
	return fake.NewClientBuilder().WithScheme(testscheme.New(t)).WithObjects(objects...).Build()
}

// startIdentityChangeSource runs the source until the test ends and returns the Sandboxes it enqueues.
func startIdentityChangeSource(t *testing.T, view *controllableView, objects client.Reader) <-chan event.GenericEvent {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	changes := make(chan event.GenericEvent)
	done := make(chan error)
	go func() { done <- identityChangeSource{view: view, objects: objects, changes: changes}.Start(ctx) }()
	t.Cleanup(func() {
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
	})
	for view.askedCount() == 0 {
		time.Sleep(time.Millisecond) // Until the source holds the signal a change would close.
	}
	return changes
}

func receive(t *testing.T, changes <-chan event.GenericEvent) string {
	t.Helper()
	select {
	case e := <-changes:
		return e.Object.GetName()
	case <-time.After(10 * time.Second):
		t.Fatal("no Sandbox enqueued")
		return ""
	}
}

func TestIdentityChangeEnqueuesEverySandbox(t *testing.T) {
	view := newControllableView()
	changes := startIdentityChangeSource(t, view, testSandboxes(t, "a", "b"))
	view.change(func(map[string]auth.Identity) {})
	got := map[string]bool{receive(t, changes): true, receive(t, changes): true}
	if !got["a"] || !got["b"] {
		t.Errorf("enqueued %v, want a and b", got)
	}
}

// A change landing while the previous change is still being enqueued must start another round: the
// view's signal for it closed before the source asked for the next one.
func TestIdentityChangeDuringEnqueueIsNotLost(t *testing.T) {
	view := newControllableView()
	changes := startIdentityChangeSource(t, view, testSandboxes(t, "only"))
	view.change(func(map[string]auth.Identity) {})
	for view.askedCount() < 2 {
		time.Sleep(time.Millisecond) // Until the source has begun the first round and is blocked sending it.
	}
	// This change lands during the first round's enqueue and must not be lost.
	view.change(func(identities map[string]auth.Identity) {
		identities["late"] = auth.Identity{Name: "late", UID: "uid"}
	})
	for round := 1; round <= 2; round++ {
		if got := receive(t, changes); got != "only" {
			t.Fatalf("round %d enqueued %q, want only", round, got)
		}
	}
}

func TestIdentityChangeRetriesAFailedList(t *testing.T) {
	view := newControllableView()
	var mu sync.Mutex
	failures := 1
	base := testSandboxes(t, "only")
	objects := interceptor.NewClient(base.(client.WithWatch), interceptor.Funcs{List: func(ctx context.Context, c client.WithWatch, list client.ObjectList, opts ...client.ListOption) error {
		mu.Lock()
		defer mu.Unlock()
		if failures > 0 {
			failures--
			return errors.New("list unavailable")
		}
		return c.List(ctx, list, opts...)
	}})
	changes := startIdentityChangeSource(t, view, objects)
	view.change(func(map[string]auth.Identity) {})
	if got := receive(t, changes); got != "only" {
		t.Errorf("enqueued %q after the failed list, want only", got)
	}
}
