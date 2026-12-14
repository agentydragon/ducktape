package main

import (
	"bytes"
	"slices"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

const (
	session  = "12345678-1234-4321-8000-123456789abc"
	registry = "git.allegedly.works/ducktape-ci/agentplane-"
	tag      = ":devel-20260101123456-abcdef0"
)

func TestRender(t *testing.T) {
	type container struct {
		Name, Image  string
		Args         []string
		VolumeMounts []struct {
			Name     string
			ReadOnly bool `yaml:"readOnly"`
		} `yaml:"volumeMounts"`
	}
	for _, service := range []string{"central-sampler", "history-service"} {
		for _, apply := range []bool{false, true} {
			mode, scope := "--dry-run", "--session="+session
			image := registry + service + tag
			if apply {
				mode, scope = "--apply", "--all"
				image = registry + service + "@sha256:" + strings.Repeat("a", 64)
			}
			t.Run(service+mode, func(t *testing.T) {
				args := []string{"--service", service, "--image", image, scope}
				if apply {
					args = append(args, mode, "--deadline-seconds=42", "--bytes-per-second=1200")
				}
				var out bytes.Buffer
				if err := render(&out, args); err != nil {
					t.Fatal(err)
				}
				var job struct {
					Kind     string
					Metadata struct{ Name, Namespace string }
					Spec     struct {
						Backoff  *int `yaml:"backoffLimit"`
						Deadline int  `yaml:"activeDeadlineSeconds"`
						Template struct {
							Metadata struct{ Labels map[string]string }
							Spec     struct {
								Token      *bool  `yaml:"automountServiceAccountToken"`
								Account    string `yaml:"serviceAccountName"`
								Readiness  []any  `yaml:"readinessGates"`
								Containers []container
								Sidecars   []container `yaml:"initContainers"`
							}
						}
					}
				}
				if err := yaml.Unmarshal(out.Bytes(), &job); err != nil {
					t.Fatal(err)
				}
				spec := job.Spec.Template.Spec
				labels := job.Spec.Template.Metadata.Labels
				if job.Kind != "Job" || job.Metadata.Name != "http-body-prune" || job.Metadata.Namespace != "agentplane-staging" ||
					job.Spec.Backoff == nil || *job.Spec.Backoff != 0 || spec.Token == nil || *spec.Token || spec.Account != service ||
					len(labels) != 1 || labels["app.kubernetes.io/name"] != service || len(spec.Readiness) != 1 || len(spec.Containers) != 1 {
					t.Fatalf("unsafe Job:\n%s", out.String())
				}
				main := spec.Containers[0]
				if main.Name != "prune" || main.Image != image || len(main.Args) == 0 ||
					main.Args[0] != "prune-http-bodies" || !slices.Contains(main.Args, scope) || !slices.Contains(main.Args, mode) ||
					slices.Contains(main.Args, "--apply") != apply || slices.Contains(main.Args, "--dry-run") == apply {
					t.Fatalf("wrong prune command: %+v", main)
				}
				for _, mount := range main.VolumeMounts {
					if !mount.ReadOnly {
						t.Fatalf("writable prune mount: %+v", mount)
					}
				}
				sampler := service == "central-sampler"
				checks := map[string]bool{
					"central-sampler-settings": sampler, "postgres-central-sampler": sampler, "history-service-config": !sampler, "postgres-sandbox-service": !sampler,
					"central-sampler-workload-tls": sampler && apply, "agentplane-workload-ca-bundle": sampler && apply, "anthropic": false,
					"/control": apply, "--guard-file=/control/health.json": apply, "--pause-file=/control/pause": apply, "--guard-max-age=30s": apply,
				}
				for token, want := range checks {
					if strings.Contains(out.String(), token) != want {
						t.Errorf("want %q present = %t", token, want)
					}
				}
				if apply {
					if job.Spec.Deadline != 42 || !slices.Contains(main.Args, "--bytes-per-second=1200") ||
						len(spec.Sidecars) != 1 || spec.Sidecars[0].Name != "control" ||
						len(spec.Sidecars[0].VolumeMounts) != 1 || spec.Sidecars[0].VolumeMounts[0].Name != "control" ||
						spec.Sidecars[0].VolumeMounts[0].ReadOnly {
						t.Fatalf("wrong apply settings:\n%s", out.String())
					}
				} else if len(spec.Sidecars) != 0 || job.Spec.Deadline != 3600 || !slices.Contains(main.Args, "--bytes-per-second=1048576") {
					t.Fatalf("wrong preview settings:\n%s", out.String())
				}
			})
		}
	}
}

func TestRenderRejectsUnsafeInput(t *testing.T) {
	for _, extra := range [][]string{
		{},
		{"--session=bogus"},
		{"--session=00000000-0000-0000-0000-000000000000"},
		{"--all", "--session=" + session},
		{"--all", "--bytes-per-second=0"},
		{"--all", "--deadline-seconds=-1"},
		{"--all", "--service=other"},
		{"--all", "--image=" + registry + "history-service" + tag},
		{"--all", "--image=" + registry + "central-sampler" + tag + "\nargs: []"},
		{"--all", "--image=untrusted:latest"},
		{"--all", "unexpected"},
	} {
		args := append([]string{"--service=central-sampler", "--image=" + registry + "central-sampler" + tag}, extra...)
		var out bytes.Buffer
		if render(&out, args) == nil || out.Len() != 0 {
			t.Errorf("rendered %q", args)
		}
	}
}

func TestMonitorRejectsUnscopedCommands(t *testing.T) {
	for _, args := range [][]string{
		{"publish", "--context=test", "--primary=postgres-1"},
		{"publish", "--pod=http-body-prune-abcde", "--primary=postgres-1"},
		{"publish", "--context=test", "--pod=central-sampler-abcde", "--primary=postgres-1"},
		{"sample", "--context=test", "--primary=other"},
		{"sample", "--context=test", "--primary=postgres-1", "--pod=http-body-prune-abcde"},
	} {
		if err := run(t.Context(), args); err == nil {
			t.Errorf("accepted %q", args)
		}
	}
}
