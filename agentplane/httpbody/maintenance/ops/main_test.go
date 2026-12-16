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
	registry = "registry-gitlab.allegedly.works/agentydragon/ducktape/agentplane-"
	tag      = ":devel-20260101123456-abcdef0"
)

type container struct {
	Name, Image   string
	RestartPolicy string `yaml:"restartPolicy"`
	Env           []struct {
		Name, Value string
		ValueFrom   struct {
			Secret struct{ Name, Key string } `yaml:"secretKeyRef"`
		} `yaml:"valueFrom"`
	}
	Args         []string
	VolumeMounts []struct {
		Name     string
		ReadOnly bool `yaml:"readOnly"`
	} `yaml:"volumeMounts"`
}

type renderedJob struct {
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

func TestRender(t *testing.T) {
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
				var job renderedJob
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
					"central-sampler-workload-tls": sampler && apply, "agentplane-workload-ca-bundle": sampler && apply, "anthropic": false, "postgres-agentplane-reader": false,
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
		{"sample", "--context=test", "--primary=postgres-1", "--disk-max-age=0"},
		{"sample", "--context=test", "--primary=postgres-1", "--pod=http-body-prune-abcde"},
	} {
		if err := run(t.Context(), args); err == nil {
			t.Errorf("accepted %q", args)
		}
	}
}

func TestRenderBulk(t *testing.T) {
	const (
		sampler = registry + "central-sampler" + tag
		history = registry + "history-service" + tag
	)
	for _, tc := range []struct {
		name   string
		args   []string
		phases []string
		apply  bool
	}{
		{"preview", []string{"--sampler-image=" + sampler, "--history-image=" + history}, []string{"sampler", "history"}, false},
		{"both", []string{"--history-image=" + history, "--sampler-image=" + sampler}, []string{"sampler", "history"}, true},
		{"sampler", []string{"--sampler-image=" + sampler}, []string{"sampler"}, true},
		{"history", []string{"--history-image=" + history}, []string{"history"}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			age := "--disk-max-age=1m15s"
			deadline, rate, floor := 172800, "--bytes-per-second=1048576", "--min-archive-free-bytes=94489280512"
			if tc.apply {
				age = "--disk-max-age=1m30s"
				tc.args = append(tc.args, "--disk-max-age=90s", "--apply", "--deadline-seconds=1234", "--bytes-per-second=777", "--backup-reserve-gib=64")
				deadline, rate, floor = 1234, "--bytes-per-second=777", "--min-archive-free-bytes=77309411328"
			}
			var out bytes.Buffer
			if err := renderBulk(&out, tc.args); err != nil {
				t.Fatal(err)
			}
			var j renderedJob
			if err := yaml.Unmarshal(out.Bytes(), &j); err != nil {
				t.Fatalf("%v\n%s", err, out.String())
			}
			spec, labels := j.Spec.Template.Spec, j.Spec.Template.Metadata.Labels
			owner := "central-sampler"
			if tc.phases[0] == "history" {
				owner = "history-service"
			}
			if strings.Contains(out.String(), "postgres-agentplane-reader") || j.Metadata.Name != "http-body-prune" || j.Spec.Backoff == nil || *j.Spec.Backoff != 0 || j.Spec.Deadline != deadline ||
				spec.Account != owner || spec.Token == nil || *spec.Token || len(spec.Readiness) != 1 ||
				labels["app.kubernetes.io/name"] != owner || labels["agentplane.allegedly.works/http-body-monitor"] != "true" ||
				len(spec.Containers) != 1 || len(spec.Sidecars) != len(tc.phases)+1 {
				t.Fatalf("unsafe Job:\n%s", out.String())
			}
			control, monitor := spec.Sidecars[0], spec.Sidecars[1]
			if control.Name != "control" || control.RestartPolicy != "Always" || len(control.Env) != 0 ||
				len(control.VolumeMounts) != 1 || control.VolumeMounts[0].Name != "control" ||
				monitor.Name != "monitor" || monitor.RestartPolicy != "Always" || monitor.Image != registry+owner+tag ||
				!slices.Equal(monitor.Args, []string{"monitor-http-body-prune", age}) ||
				len(monitor.Env) != 1 || monitor.Env[0].Name != "HTTP_BODY_MONITOR_DATABASE_URL" ||
				monitor.Env[0].ValueFrom.Secret.Name != "postgres-http-body-monitor" || monitor.Env[0].ValueFrom.Secret.Key != "uri" ||
				len(monitor.VolumeMounts) != 1 || monitor.VolumeMounts[0].Name != "health" || monitor.VolumeMounts[0].ReadOnly {
				t.Fatalf("unexpected sidecars %+v", spec.Sidecars)
			}
			work := append(spec.Sidecars[2:], spec.Containers[0])
			for i, c := range work {
				isSampler := tc.phases[i] == "sampler"
				image, secret := history, "postgres-sandbox-service"
				if isSampler {
					image, secret = sampler, "postgres-central-sampler"
				}
				if c.Name != tc.phases[i] || c.RestartPolicy != "" || c.Image != image || len(c.Env) != 2 || c.Env[1].ValueFrom.Secret.Name != secret ||
					c.Args[0] != "prune-http-bodies" || slices.Contains(c.Args, "--apply") != tc.apply || slices.Contains(c.Args, "--dry-run") == tc.apply {
					t.Fatalf("unexpected phase %+v", c)
				}
				for _, want := range []string{"--all", rate, floor, "--guard-file=/health/health.json", "--guard-max-age=30s", "--pause-file=/control/pause"} {
					if !slices.Contains(c.Args, want) {
						t.Fatalf("%s missing %s", c.Name, want)
					}
				}
				var mounts []string
				for _, mount := range c.VolumeMounts {
					if !mount.ReadOnly {
						t.Fatalf("writable mount in %s", c.Name)
					}
					mounts = append(mounts, mount.Name)
				}
				want := []string{c.Name + "-settings", "health", "control"}
				if isSampler && tc.apply {
					want = append(want, "workload-tls", "workload-trust")
				}
				if !slices.Equal(mounts, want) {
					t.Fatalf("%s mounts %v", c.Name, mounts)
				}
			}
		})
	}
}

func TestRenderBulkInvalid(t *testing.T) {
	valid := "--sampler-image=" + registry + "central-sampler" + tag
	for _, args := range [][]string{
		{},
		{"--apply"},
		{valid, "--history-image=latest"},
		{valid, "--history-image="},
		{"--sampler-image=", "--history-image=" + registry + "history-service" + tag},
		{"--history-image=" + registry + "central-sampler" + tag},
		{valid, "--disk-max-age=0"},
		{valid, "--disk-max-age=-1s"},
		{valid, "--backup-reserve-gib=0"},
		{valid, "--backup-reserve-gib=8589934584"},
		{valid, "--deadline-seconds=0"},
		{valid, "--bytes-per-second=-1"},
		{valid, "--session=" + session},
	} {
		var out bytes.Buffer
		if renderBulk(&out, args) == nil || out.Len() != 0 {
			t.Fatalf("rendered %q", args)
		}
	}
}

func TestRenderBulkLegacyWriter(t *testing.T) {
	const (
		sampler  = "--sampler-image=" + registry + "central-sampler" + tag
		history  = "--history-image=" + registry + "history-service" + tag
		writer   = "--legacy-sampler-writer=test/central-sampler/12345678-1234-4321-8000-123456789abd"
		selected = "--legacy-sampler-session=" + session
	)
	for _, args := range [][]string{
		{sampler, history, writer, selected, "--apply"}, {sampler, writer, selected}, {history, writer, "--apply"},
	} {
		var out bytes.Buffer
		if err := renderBulk(&out, args); err != nil {
			t.Fatal(err)
		}
		var j renderedJob
		if err := yaml.Unmarshal(out.Bytes(), &j); err != nil {
			t.Fatal(err)
		}
		spec := j.Spec.Template.Spec
		if strings.Contains(out.String(), "workload-tls") || strings.Contains(out.String(), "workload-trust") ||
			strings.Contains(out.String(), "postgres-agentplane-reader") != slices.Contains(args, sampler) ||
			len(spec.Sidecars) < 2 || spec.Sidecars[1].Name != "monitor" || len(spec.Sidecars[1].Env) != 1 {
			t.Fatalf("invalid credentials or monitor:\n%s", out.String())
		}
		work := append(spec.Sidecars[2:], spec.Containers[0])
		if slices.Contains(args, sampler) && work[0].Name != "sampler" {
			t.Fatalf("Sampler must run first: %+v", work)
		}
		for _, c := range work {
			if !slices.Contains(c.Args, writer) || !slices.Contains(c.Args, "--min-archive-free-bytes=94489280512") ||
				!slices.Contains(c.Args, "--guard-file=/health/health.json") || slices.Contains(c.Args, "--apply") != slices.Contains(args, "--apply") {
				t.Fatalf("wrong scope or guard: %+v", c)
			}
			if c.Name == "sampler" {
				if slices.Contains(c.Args, "--all") || !slices.Contains(c.Args, "--session="+session) ||
					len(c.Env) != 4 || c.Env[2].Name != "PGPASSWORD" || c.Env[2].ValueFrom.Secret.Name != "postgres-agentplane-reader" ||
					c.Env[2].ValueFrom.Secret.Key != "password" || c.Env[3].Name != "AGENTPLANE_HISTORY_DATABASE_URL" ||
					c.Env[3].Value != "postgresql://agentplane_reader@postgres-rw.agentplane-staging.svc:5432/sandbox_service" {
					t.Fatalf("invalid targeted Sampler: %+v", c)
				}
			} else if c.Name != "history" || !slices.Contains(c.Args, "--all") || len(c.Env) != 2 {
				t.Fatalf("invalid History scan: %+v", c)
			}
		}
	}
	for _, args := range [][]string{
		{sampler, writer},
		{sampler, selected},
		{history, writer, selected},
		{history, "--legacy-sampler-writer="},
		{sampler, writer, "--legacy-sampler-session="},
		{sampler, writer, "--legacy-sampler-session=invalid"},
		{history, "--legacy-sampler-writer=test/sampler/" + strings.ToUpper(session)},
		{history, "--legacy-sampler-writer=wrong.namespace/sampler/" + session},
		{history, "--legacy-sampler-writer=test/sampler\nargs: []/" + session},
	} {
		var out bytes.Buffer
		if renderBulk(&out, args) == nil || out.Len() != 0 {
			t.Fatalf("rendered %q", args)
		}
	}
}
