package recordstore

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/environments/testing/testscheme"
	sandboxapi "github.com/agentydragon/ducktape/agentplane/sandboxes/api"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

func TestReaderServesSandboxesFromRowsAndOtherKindsFromObjects(t *testing.T) {
	store := openMigrated(t)
	for _, sandbox := range []*sandboxapi.Sandbox{
		testSandbox("test-box-c", firstUID, "test-template", "5"),
		testSandbox("test-box-a", secondUID, "test-template", "6"),
		testSandbox("test-box-b", thirdUID, "test-template", "7"),
	} {
		put(t, store, sandbox)
	}
	elsewhere := testSandbox("test-box-elsewhere", "00000000-0000-0000-0000-000000000004", "test-template", "8")
	elsewhere.Namespace = "test-other-sandboxes"
	put(t, store, elsewhere)
	unrecorded := testSandbox("test-box-unrecorded", "00000000-0000-0000-0000-000000000005", "test-template", "9")
	account := &corev1.ServiceAccount{ObjectMeta: metav1.ObjectMeta{Namespace: testNamespace, Name: "test-box-a"}}
	reader := Reader{Store: store, Objects: fake.NewClientBuilder().WithScheme(testscheme.New(t)).WithObjects(unrecorded, account).Build()}

	var names []string
	var page sandboxapi.SandboxList
	for {
		if err := reader.List(t.Context(), &page, client.InNamespace(testNamespace), client.Limit(2), client.Continue(page.Continue)); err != nil {
			t.Fatal(err)
		}
		for _, item := range page.Items {
			names = append(names, item.Name+"@"+item.ResourceVersion)
		}
		if page.Continue == "" {
			break
		}
	}
	if want := []string{"test-box-a@6", "test-box-b@7", "test-box-c@5"}; !slices.Equal(names, want) {
		t.Fatalf("listed %v, want %v", names, want)
	}

	var sandbox sandboxapi.Sandbox
	if err := reader.Get(t.Context(), types.NamespacedName{Namespace: testNamespace, Name: "test-box-b"}, &sandbox); err != nil {
		t.Fatal(err)
	}
	if sandbox.UID != thirdUID || sandbox.ResourceVersion != "7" || sandbox.Spec.Template != "test-template" {
		t.Fatalf("got %+v", sandbox)
	}
	if err := reader.Get(t.Context(), client.ObjectKeyFromObject(unrecorded), &sandbox); !apierrors.IsNotFound(err) {
		t.Fatalf("a Sandbox without a row read %v, want NotFound", err)
	}
	if err := reader.Get(t.Context(), client.ObjectKeyFromObject(account), &corev1.ServiceAccount{}); err != nil {
		t.Fatalf("ServiceAccount read: %v", err)
	}
	if err := reader.List(t.Context(), &page, client.InNamespace(testNamespace), client.MatchingLabels{"test.example/label": "x"}); err == nil {
		t.Fatal("a label selector was accepted although rows cannot answer it")
	}
}

// received waits for the next value from values.
func received[T any](t *testing.T, ctx context.Context, values <-chan T, what string) T {
	t.Helper()
	var value T
	select {
	case value = <-values:
	case <-ctx.Done():
		t.Fatalf("%s: %v", what, ctx.Err())
	}
	return value
}

func TestRowChangesWakeTheirSubscribers(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	store := openMigrated(t)
	if err := store.Ready(); err == nil {
		t.Fatal("ready before listening")
	}
	if err := store.Listen(ctx); err != nil {
		t.Fatal(err)
	}
	if err := store.Ready(); err != nil {
		t.Fatal(err)
	}
	followed := types.NamespacedName{Namespace: testNamespace, Name: "test-box"}
	changed, stopName, err := store.SubscribeName(followed)
	if err != nil {
		t.Fatal(err)
	}
	defer stopName()
	names := make(chan types.NamespacedName, 8)
	_, stopNames, err := store.SubscribeNames(func(name types.NamespacedName) { names <- name })
	if err != nil {
		t.Fatal(err)
	}
	defer stopNames()

	created := testSandbox("test-box", "", "test-template", "")
	if err := store.Create(ctx, created); err != nil {
		t.Fatal(err)
	}
	received(t, ctx, changed, "followed row created")
	if got := received(t, ctx, names, "create"); got != followed {
		t.Fatalf("create named %v", got)
	}
	if err := store.Create(ctx, testSandbox("test-box-other", "", "test-template", "")); err != nil {
		t.Fatal(err)
	}
	if got := received(t, ctx, names, "second create"); got.Name != "test-box-other" {
		t.Fatalf("the second create named %v", got)
	}
	if err := store.RequestDeletion(ctx, created); err != nil {
		t.Fatal(err)
	}
	received(t, ctx, changed, "followed row's deletion")
	if got := received(t, ctx, names, "deletion"); got != followed {
		t.Fatalf("deletion named %v", got)
	}
}
