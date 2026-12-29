package recordstore

import (
	"database/sql"
	"fmt"
	"io/fs"
	"strings"
	"testing"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/environmentapi"
	"github.com/agentydragon/ducktape/agentplane/testing/postgres"
	"github.com/google/uuid"
	"k8s.io/apimachinery/pkg/api/equality"
	"k8s.io/apimachinery/pkg/types"
)

// Migration 40 is a single statement. Exercise it on the legacy rows without
// deleting Goose history or replaying subsequent schema changes.
func convertAgain(t *testing.T, db *sql.DB) error {
	t.Helper()
	statement, err := fs.ReadFile(schema.Files, "00040_convert_template_environments.sql")
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.ExecContext(t.Context(), string(statement))
	return err
}

func podTemplate(memoryLimit string) string {
	return fmt.Sprintf(`{"spec": {"containers": [{"name": "environment-runtime"}, {"name": "codex-executor", "resources": {
		"requests": {"cpu": "250m", "memory": "1Gi", "ephemeral-storage": "2Gi"}, "limits": {"cpu": "2", "memory": %q}}}]}}`, memoryLimit)
}

// onTemplate leaves environment's row as it was before specs, on a new template of its name with this Pod, or with a VM
// when pod is empty.
func onTemplate(t *testing.T, store *Store, environment *environmentapi.Environment, pod string) {
	t.Helper()
	backend, podColumn, vmColumn := "pod", new(pod), (*string)(nil)
	if pod == "" {
		backend, podColumn, vmColumn = "vm", nil, new("{}")
	}
	template := uuid.New()
	postgres.Exec(t, store.db, `INSERT INTO environment_template (name, uid, backend, pod, vm, state_name, state_claim, state_layout)
		VALUES ($1, $2, $3, $4, $5, 'state', '{}', 'DirectoryTree')`, environment.Name, template, backend, podColumn, vmColumn)
	postgres.Exec(t, store.db, "UPDATE sandbox_record SET template_uid = $1, backend_proto = NULL WHERE uid = $2", template, environment.UID)
}

func createOnTemplate(t *testing.T, store *Store, name string, backend *environmentapi.Backend, pod string) *environmentapi.Environment {
	t.Helper()
	environment := launchableOn(t, store, name, backend)
	if err := store.Create(t.Context(), environment); err != nil {
		t.Fatal(err)
	}
	onTemplate(t, store, environment, pod)
	return environment
}

// createWithoutVolumes records an Environment that owns its claims, on a template.
func createWithoutVolumes(t *testing.T, store *Store, name string) *environmentapi.Environment {
	t.Helper()
	environment := testEnvironment(name, types.UID(uuid.NewString()), "1")
	put(t, store, environment)
	onTemplate(t, store, environment, podTemplate("8Gi"))
	return environment
}

func TestTemplateEnvironmentsGetTheSpecThatStartsTheSameWorkload(t *testing.T) {
	store := openMigrated(t)
	pod := createOnTemplate(t, store, "pod", podBackend(), podTemplate("8Gi"))
	vm := createOnTemplate(t, store, "vm", &environmentapi.Backend{KubernetesVM: &environmentapi.KubernetesVM{}}, "")
	// Without Volumes it fits no spec, but it will never start again.
	deleting := createWithoutVolumes(t, store, "deleting")
	if err := store.RequestDeletion(t.Context(), deleting); err != nil {
		t.Fatal(err)
	}

	if err := convertAgain(t, store.db); err != nil {
		t.Fatal(err)
	}
	for _, before := range []*environmentapi.Environment{pod, vm} {
		got := get(t, store, before)
		if got.Revision == before.Revision {
			t.Errorf("%s: a writer that read the old record could still write it", got.Name)
		}
		want := before.DeepCopy()
		want.Revision = got.Revision
		if !equality.Semantic.DeepEqual(got, want) {
			t.Errorf("converted %+v, want %+v", got, want)
		}
		// Later writes keep the spec.
		got.Spec.Running = false
		if err := store.WriteSpec(t.Context(), got); err != nil {
			t.Fatal(err)
		}
	}
	if got := get(t, store, deleting); got.Spec.Backend != nil {
		t.Errorf("deleting Environment converted to %+v", got.Spec.Backend)
	}
}

func TestConversionRefusesAnEnvironmentNoSpecMatches(t *testing.T) {
	for name, create := range map[string]func(t *testing.T, store *Store, name string){
		"other-sizes": func(t *testing.T, store *Store, name string) {
			createOnTemplate(t, store, name, podBackend(), podTemplate("16Gi"))
		},
		"no-volumes": func(t *testing.T, store *Store, name string) { createWithoutVolumes(t, store, name) },
	} {
		t.Run(name, func(t *testing.T) {
			store := openMigrated(t)
			fits := createOnTemplate(t, store, "fits", podBackend(), podTemplate("8Gi"))
			create(t, store, name)
			// The operator needs the name to investigate.
			if err := convertAgain(t, store.db); err == nil || !strings.Contains(err.Error(), name) {
				t.Fatalf("conversion = %v, want a refusal naming %s", err, name)
			}
			if got := get(t, store, fits); got.Spec.Backend != nil {
				t.Fatal("a refused conversion changed another Environment")
			}
		})
	}
}
