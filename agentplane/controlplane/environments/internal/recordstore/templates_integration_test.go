package recordstore

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/templatespec"
	"github.com/agentydragon/ducktape/agentplane/postgres/migrate/migratetest"
	"github.com/agentydragon/ducktape/agentplane/testing/channeltest"
	"github.com/agentydragon/ducktape/agentplane/testing/postgres"
	"github.com/google/uuid"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/equality"
	kubevirtv1 "kubevirt.io/api/core/v1"
)

const testTemplate = "test-template"

func templateSpec(stateVolume string) *templatespec.SandboxTemplateSpec {
	return &templatespec.SandboxTemplateSpec{
		Pod:           &corev1.PodTemplateSpec{},
		StateVolume:   templatespec.StateVolume{Name: stateVolume, Layout: templatespec.VolumeLayout{Type: templatespec.DirectoryTree}},
		RuntimeVolume: &templatespec.StateVolume{Name: "test-runtime", Layout: templatespec.VolumeLayout{Type: templatespec.DirectoryTree}},
	}
}

func TestTemplateWritesApplyOnlyToTheTemplateTheCallerNames(t *testing.T) {
	store := openMigrated(t)
	ctx := t.Context()
	created, err := store.CreateTemplate(ctx, testTemplate, templateSpec("test-state"), nil)
	if err != nil {
		t.Fatal(err)
	}
	if created.UID == uuid.Nil {
		t.Fatal("created template has no UID")
	}
	if _, err := store.CreateTemplate(ctx, testTemplate, templateSpec("test-state"), nil); !errors.Is(err, ErrTemplateExists) {
		t.Fatalf("second create of the name = %v, want ErrTemplateExists", err)
	}
	if _, err := store.UpdateTemplate(ctx, testTemplate, uuid.New(), templateSpec("test-other")); !errors.Is(err, ErrTemplateReplaced) {
		t.Fatalf("update naming another UID = %v, want ErrTemplateReplaced", err)
	}
	if _, err := store.UpdateTemplate(ctx, "test-missing", created.UID, templateSpec("test-other")); !errors.Is(err, ErrTemplateNotFound) {
		t.Fatalf("update of a missing name = %v, want ErrTemplateNotFound", err)
	}
	if _, err := store.UpdateTemplate(ctx, testTemplate, created.UID, templateSpec("test-updated")); err != nil {
		t.Fatal(err)
	}
	got, err := store.Template(ctx, testTemplate)
	if err != nil || got.UID != created.UID || !equality.Semantic.DeepEqual(got.Spec, *templateSpec("test-updated")) {
		t.Fatalf("template after update = %+v, %v", got, err)
	}
	if err := store.DeleteTemplate(ctx, testTemplate, uuid.New()); !errors.Is(err, ErrTemplateReplaced) {
		t.Fatalf("delete naming another UID = %v, want ErrTemplateReplaced", err)
	}
	if err := store.DeleteTemplate(ctx, testTemplate, created.UID); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Template(ctx, testTemplate); !errors.Is(err, ErrTemplateNotFound) {
		t.Fatalf("template after delete: %v, want ErrTemplateNotFound", err)
	}
	if err := store.DeleteTemplate(ctx, testTemplate, created.UID); !errors.Is(err, ErrTemplateNotFound) {
		t.Fatalf("second delete = %v, want ErrTemplateNotFound", err)
	}
}

func TestKeyedTemplateCreateReturnsWhatItMadeAndNeverItsSuccessor(t *testing.T) {
	store := openMigrated(t)
	ctx := t.Context()
	key := TemplateCreateKey{Caller: "spiffe://test/writer", Key: "test-key"}
	created, err := store.CreateTemplate(ctx, testTemplate, templateSpec("test-state"), &key)
	if err != nil {
		t.Fatal(err)
	}
	retried, err := store.CreateTemplate(ctx, testTemplate, templateSpec("test-state"), &key)
	if err != nil || retried.UID != created.UID {
		t.Fatalf("retry = %+v, %v; want UID %s", retried, err, created.UID)
	}
	if _, err := store.CreateTemplate(ctx, testTemplate, templateSpec("test-other"), &key); !errors.Is(err, ErrTemplateExists) {
		t.Fatalf("another spec under the key = %v, want ErrTemplateExists", err)
	}
	other := TemplateCreateKey{Caller: "spiffe://test/other-writer", Key: key.Key}
	if _, err := store.CreateTemplate(ctx, testTemplate, templateSpec("test-state"), &other); !errors.Is(err, ErrTemplateExists) {
		t.Fatalf("another caller's create of the name = %v, want ErrTemplateExists", err)
	}
	if got, err := store.TemplateCreatedBy(ctx, testTemplate, key); err != nil || got.UID != created.UID {
		t.Fatalf("template created by the key = %+v, %v", got, err)
	}
	if _, err := store.TemplateCreatedBy(ctx, testTemplate, other); !errors.Is(err, ErrTemplateNotFound) {
		t.Fatalf("template created by an unused key = %v, want ErrTemplateNotFound", err)
	}

	if err := store.DeleteTemplate(ctx, testTemplate, created.UID); err != nil {
		t.Fatal(err)
	}
	if _, err := store.CreateTemplate(ctx, testTemplate, templateSpec("test-state"), &key); !errors.Is(err, ErrTemplateExists) {
		t.Fatalf("retry after its template was deleted = %v, want ErrTemplateExists", err)
	}
	successor, err := store.CreateTemplate(ctx, testTemplate, templateSpec("test-state"), nil)
	if err != nil || successor.UID == created.UID {
		t.Fatalf("successor = %+v, %v; want a new UID", successor, err)
	}
	if _, err := store.TemplateCreatedBy(ctx, testTemplate, key); !errors.Is(err, ErrTemplateNotFound) {
		t.Fatalf("the key's template after a successor took the name = %v, want ErrTemplateNotFound", err)
	}
}

func TestConcurrentRetriesOfAKeyedCreateMakeOneTemplate(t *testing.T) {
	store := openMigrated(t)
	key := TemplateCreateKey{Caller: "spiffe://test/writer", Key: "test-key"}
	const attempts = 8
	uids := make([]uuid.UUID, attempts)
	errs := make([]error, attempts)
	var wg sync.WaitGroup
	for i := range attempts {
		wg.Go(func() {
			created, err := store.CreateTemplate(t.Context(), testTemplate, templateSpec("test-state"), &key)
			uids[i], errs[i] = created.UID, err
		})
	}
	wg.Wait()
	for i := range attempts {
		if errs[i] != nil || uids[i] != uids[0] {
			t.Fatalf("attempt %d = %s, %v; want every attempt to return %s", i, uids[i], errs[i], uids[0])
		}
	}
}

func TestTemplateWritesNotifyTheirName(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	store := openMigrated(t)
	if err := store.Listen(ctx); err != nil {
		t.Fatal(err)
	}
	names := make(chan string, 8)
	_, stop, err := store.SubscribeTemplateNames(func(name string) { names <- name })
	if err != nil {
		t.Fatal(err)
	}
	defer stop()

	created, err := store.CreateTemplate(ctx, testTemplate, templateSpec("test-state"), nil)
	if err != nil {
		t.Fatal(err)
	}
	if got := channeltest.Receive(t, ctx, names, "create"); got != testTemplate {
		t.Fatalf("create named %q", got)
	}
	// A create refused for a taken name changes nothing, so the next name is the next write's.
	if _, err := store.CreateTemplate(ctx, testTemplate, templateSpec("test-state"), nil); !errors.Is(err, ErrTemplateExists) {
		t.Fatalf("second create of the name = %v, want ErrTemplateExists", err)
	}
	if _, err := store.CreateTemplate(ctx, "test-template-other", templateSpec("test-state"), nil); err != nil {
		t.Fatal(err)
	}
	if got := channeltest.Receive(t, ctx, names, "second create"); got != "test-template-other" {
		t.Fatalf("after a refused create, the next change named %q", got)
	}
	if _, err := store.UpdateTemplate(ctx, testTemplate, created.UID, templateSpec("test-updated")); err != nil {
		t.Fatal(err)
	}
	if got := channeltest.Receive(t, ctx, names, "update"); got != testTemplate {
		t.Fatalf("update named %q", got)
	}
	if err := store.DeleteTemplate(ctx, testTemplate, created.UID); err != nil {
		t.Fatal(err)
	}
	if got := channeltest.Receive(t, ctx, names, "delete"); got != testTemplate {
		t.Fatalf("delete named %q", got)
	}
	if got, err := store.TemplateNames(ctx); err != nil || !slices.Equal(got, []string{"test-template-other"}) {
		t.Fatalf("template names = %v, %v", got, err)
	}
}

func TestTemplateFieldsUpgrade(t *testing.T) {
	ctx := t.Context()
	url := integrationDatabase.Clone(t)
	db := postgres.Open(t, url)
	migratetest.UpTo(t, db, schema, 28)
	class := "fast"
	pod := templateSpec("state")
	pod.Pod.Annotations = map[string]string{"example.test/note": "before\x00after\x01_\\u0000"}
	pod.Pod.Spec.Containers = []corev1.Container{{Name: "runner", Image: "example.invalid/runner"}}
	pod.StateVolume.Claim.StorageClassName = &class
	vm := templateSpec("vm-state")
	vm.Pod = nil
	vm.VM = &kubevirtv1.VirtualMachineSpec{Template: &kubevirtv1.VirtualMachineInstanceTemplateSpec{}}
	fc := templateSpec("fc-state")
	fc.Pod = nil
	fc.Firecracker = &templatespec.FirecrackerTemplate{Pod: *pod.Pod, BootImage: "boot", RunnerImage: "runner", VCPUCount: 4, MemoryMiB: 4096}
	fc.StateVolume.Layout = templatespec.VolumeLayout{Type: templatespec.RawDiskImage, Filesystem: "ext4"}
	fc.WorkspaceVolume = &templatespec.WorkspaceVolume{Name: "workspace", Layout: fc.StateVolume.Layout, Claim: pod.StateVolume.Claim}
	specs := map[string]*templatespec.SandboxTemplateSpec{"pod": pod, "vm": vm, "fc": fc}
	ids := map[string]uuid.UUID{}
	specs["legacy"] = fc
	for name, spec := range specs {
		ids[name] = uuid.New()
		raw, err := json.Marshal(spec)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := db.ExecContext(ctx, "INSERT INTO environment_template(name,uid,spec) VALUES ($1,$2,$3)", name, ids[name], raw); err != nil {
			t.Fatal(err)
		}
		if _, err := db.ExecContext(ctx, "INSERT INTO environment_template_create_key(name,caller,key,digest,template_uid) VALUES ($1,'caller','key',$2,$3)", name, fmt.Sprintf("%x", sha256.Sum256(raw)), ids[name]); err != nil {
			t.Fatal(err)
		}
	}
	// A previous replica replaces a Firecracker template during the writer rollout.
	migratetest.UpTo(t, db, schema, 30)
	raw, err := json.Marshal(pod)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, "UPDATE environment_template SET spec=$1 WHERE name='legacy'", raw); err != nil {
		t.Fatal(err)
	}
	delete(specs, "legacy")
	if err := Up(ctx, db); err != nil {
		t.Fatal(err)
	}
	if postgres.Count(t, db, `SELECT count(*) FROM pg_attribute WHERE attrelid='environment_template'::regclass AND attname='spec' AND NOT attisdropped`) != 0 {
		t.Fatal("legacy template spec still present")
	}
	store, err := Open(ctx, url, 4)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	// Earlier templates get a Runtime volume claimed like their state volume.
	for _, spec := range []*templatespec.SandboxTemplateSpec{pod, vm, fc} {
		spec.RuntimeVolume = &templatespec.StateVolume{Name: "runtime", Claim: spec.StateVolume.Claim, Layout: spec.StateVolume.Layout}
	}
	for name, spec := range specs {
		got, err := store.TemplateByUID(ctx, ids[name].String())
		if err != nil || got.Name != name || !equality.Semantic.DeepEqual(got.Spec, *spec) {
			t.Fatalf("upgraded %s: %+v, %v", name, got, err)
		}
	}

	// Replacing a different backend must clear its optional fields and preserve the UID.
	for name, spec := range specs {
		if _, err := store.UpdateTemplate(ctx, "pod", ids["pod"], spec); err != nil {
			t.Fatal(err)
		}
		got, err := store.Template(ctx, "pod")
		if err != nil || got.UID != ids["pod"] || !equality.Semantic.DeepEqual(got.Spec, *spec) {
			t.Fatalf("typed update %s: %+v, %v", name, got, err)
		}
	}
	got, err := store.TemplateCreatedBy(ctx, "legacy", TemplateCreateKey{Caller: "caller", Key: "key"})
	if err != nil || !equality.Semantic.DeepEqual(got.Spec, *pod) {
		t.Fatalf("legacy update: %+v, %v", got, err)
	}
}
