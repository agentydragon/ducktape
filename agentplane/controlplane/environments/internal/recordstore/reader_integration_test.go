package recordstore

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/environmentapi"
	"github.com/agentydragon/ducktape/agentplane/testing/channeltest"
	"k8s.io/apimachinery/pkg/types"
)

func TestRecordPagesAndExactReadsAreNamespaceScoped(t *testing.T) {
	store := openMigrated(t)
	for _, environment := range []*environmentapi.Environment{
		testEnvironment("test-box-c", firstUID, "test-template", "5"),
		testEnvironment("test-box-a", secondUID, "test-template", "6"),
		testEnvironment("test-box-b", thirdUID, "test-template", "7"),
	} {
		put(t, store, environment)
	}
	elsewhere := testEnvironment("test-box-elsewhere", "00000000-0000-0000-0000-000000000004", "test-template", "8")
	elsewhere.Namespace = "test-other-sandboxes"
	put(t, store, elsewhere)
	var names []string
	var after string
	for {
		page, next, err := store.ListPage(t.Context(), testNamespace, after, 2)
		if err != nil {
			t.Fatal(err)
		}
		for _, item := range page {
			names = append(names, item.Name+"@"+item.ResourceVersion)
		}
		after = next
		if next == "" {
			break
		}
	}
	if want := []string{"test-box-a@6", "test-box-b@7", "test-box-c@5"}; !slices.Equal(names, want) {
		t.Fatalf("listed %v, want %v", names, want)
	}

	environment, err := store.Get(t.Context(), types.NamespacedName{Namespace: testNamespace, Name: "test-box-b"})
	if err != nil {
		t.Fatal(err)
	}
	if environment.UID != thirdUID || environment.ResourceVersion != "7" || environment.Spec.Template != "test-template" {
		t.Fatalf("got %+v", environment)
	}
	byUID, err := store.GetByUID(t.Context(), testNamespace, string(environment.UID))
	if err != nil || byUID.Name != environment.Name || byUID.ResourceVersion != environment.ResourceVersion {
		t.Fatalf("by UID = %+v, %v", byUID, err)
	}
	for _, uid := range []string{string(elsewhere.UID), "invalid", "", "{" + string(environment.UID) + "}"} {
		if _, err := store.GetByUID(t.Context(), testNamespace, uid); !errors.Is(err, ErrNotFound) {
			t.Errorf("GetByUID(%q) = %v", uid, err)
		}
	}
	if _, err := store.Get(t.Context(), types.NamespacedName{Namespace: testNamespace, Name: elsewhere.Name}); !errors.Is(err, ErrNotFound) {
		t.Errorf("missing record: %v", err)
	}
	if _, _, err := store.ListPage(t.Context(), "", "", 2); err == nil {
		t.Fatal("unscoped page accepted")
	}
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

	created := testEnvironment("test-box", "", "test-template", "")
	if err := store.Create(ctx, created); err != nil {
		t.Fatal(err)
	}
	channeltest.Receive(t, ctx, changed, "followed row created")
	if got := channeltest.Receive(t, ctx, names, "create"); got != followed {
		t.Fatalf("create named %v", got)
	}
	if err := store.Create(ctx, testEnvironment("test-box-other", "", "test-template", "")); err != nil {
		t.Fatal(err)
	}
	if got := channeltest.Receive(t, ctx, names, "second create"); got.Name != "test-box-other" {
		t.Fatalf("the second create named %v", got)
	}
	if err := store.RequestDeletion(ctx, created); err != nil {
		t.Fatal(err)
	}
	channeltest.Receive(t, ctx, changed, "followed row's deletion")
	if got := channeltest.Receive(t, ctx, names, "deletion"); got != followed {
		t.Fatalf("deletion named %v", got)
	}
}
