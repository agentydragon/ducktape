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

func TestRenderJournal(t *testing.T) {
	const (
		sampler = registry + "central-sampler" + tag
		digest  = registry + "central-sampler@sha256:" + "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	)
	for _, tc := range []struct {
		name, image string
		scope       []string
		apply       bool
		deadline    int
		rate        string
		recentTail  string
		diskAge     string
		archive     string
	}{
		{"all preview", sampler, []string{"--all", "--dry-run"}, false, 172800, "--bytes-per-second=1048576", "--recent-tail=4096", "--disk-max-age=1m15s", "--min-archive-free-bytes=94489280512"},
		{"sessions preview", sampler, []string{"--session=" + session, "--session=aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa", "--recent-tail=8192"}, false, 172800, "--bytes-per-second=1048576", "--recent-tail=8192", "--disk-max-age=1m15s", "--min-archive-free-bytes=94489280512"},
		{"apply ranges", digest, []string{"--apply", "--range=" + session + ":0:42", "--range=aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa:20:84", "--recent-tail=4096", "--deadline-seconds=1234", "--bytes-per-second=777", "--backup-reserve-gib=64", "--disk-max-age=90s"}, true, 1234, "--bytes-per-second=777", "--recent-tail=4096", "--disk-max-age=1m30s", "--min-archive-free-bytes=77309411328"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			args := append([]string{"--sampler-image=" + tc.image}, tc.scope...)
			var out bytes.Buffer
			if err := renderJournal(&out, args); err != nil {
				t.Fatal(err)
			}
			var j renderedJob
			if err := yaml.Unmarshal(out.Bytes(), &j); err != nil {
				t.Fatalf("%v\n%s", err, out.String())
			}
			spec, labels := j.Spec.Template.Spec, j.Spec.Template.Metadata.Labels
			if j.Kind != "Job" || j.Metadata.Name != "http-body-prune" || j.Metadata.Namespace != "agentplane-staging" ||
				j.Spec.Backoff == nil || *j.Spec.Backoff != 0 || j.Spec.Deadline != tc.deadline ||
				spec.Account != "central-sampler" || spec.Token == nil || *spec.Token || len(spec.Readiness) != 1 ||
				labels["app.kubernetes.io/name"] != "central-sampler" || labels["agentplane.allegedly.works/http-body-monitor"] != "true" ||
				len(spec.Containers) != 1 || len(spec.Sidecars) != 2 {
				t.Fatalf("unsafe Journal Job:\n%s", out.String())
			}
			control, monitor, main := spec.Sidecars[0], spec.Sidecars[1], spec.Containers[0]
			if control.Name != "control" || control.RestartPolicy != "Always" || len(control.Env) != 0 ||
				len(control.VolumeMounts) != 1 || control.VolumeMounts[0].Name != "control" || control.VolumeMounts[0].ReadOnly ||
				monitor.Name != "monitor" || monitor.RestartPolicy != "Always" || monitor.Image != tc.image ||
				!slices.Equal(monitor.Args, []string{"monitor-journal-maintenance", tc.diskAge}) || len(monitor.Env) != 1 ||
				monitor.Env[0].Name != "JOURNAL_MONITOR_DATABASE_URL" ||
				monitor.Env[0].ValueFrom.Secret.Name != "postgres-http-body-monitor" ||
				len(monitor.VolumeMounts) != 1 || monitor.VolumeMounts[0].Name != "health" || monitor.VolumeMounts[0].ReadOnly {
				t.Fatalf("wrong sidecars: %+v", spec.Sidecars)
			}
			wantMode := "--dry-run"
			if tc.apply {
				wantMode = "--apply"
			}
			if main.Name != "sampler" || main.Image != tc.image || len(main.Args) < len(tc.scope)+1 ||
				main.Args[0] != "bulk-reclaim-journal" || !slices.Contains(main.Args, wantMode) ||
				slices.Contains(main.Args, "--apply") != tc.apply || slices.Contains(main.Args, "--dry-run") == tc.apply ||
				!slices.Contains(main.Args, tc.rate) || !slices.Contains(main.Args, tc.recentTail) ||
				!slices.Contains(main.Args, "--lock-wait=5s") || !slices.Contains(main.Args, "--lock-hold=250ms") ||
				!slices.Contains(main.Args, "--pause-file=/control/pause") || !slices.Contains(main.Args, "--guard-check-interval=5s") ||
				!slices.Contains(main.Args, "--guard-max-age=30s") || !slices.Contains(main.Args, "--guard-file=/health/health.json") ||
				!slices.Contains(main.Args, tc.archive) {
				t.Fatalf("wrong journal command: %+v", main)
			}
			for _, scopeArg := range tc.scope {
				if scopeArg == "--dry-run" || scopeArg == "--apply" || scopeArg == "--recent-tail=4096" ||
					scopeArg == "--deadline-seconds=1234" || scopeArg == "--bytes-per-second=777" ||
					scopeArg == "--backup-reserve-gib=64" || scopeArg == "--disk-max-age=90s" {
					continue
				}
				if !slices.Contains(main.Args, scopeArg) {
					t.Errorf("missing scope argument %s in %+v", scopeArg, main.Args)
				}
			}
			if tc.apply {
				if len(main.Env) != 2 || main.Env[0].Name != "AGENTPLANE_CENTRAL_SAMPLER_CONFIG" ||
					main.Env[1].Name != "AGENTPLANE_CENTRAL_SAMPLER_DATABASE_URL" ||
					strings.Contains(out.String(), "postgres-sandbox-service") || strings.Contains(out.String(), "AGENTPLANE_HISTORY_DATABASE_URL") ||
					!strings.Contains(out.String(), "central-sampler-workload-tls") || !strings.Contains(out.String(), "agentplane-workload-ca-bundle") {
					t.Fatalf("apply credentials or TLS are wrong:\n%s", out.String())
				}
			} else if len(main.Env) != 4 || main.Env[2].Name != "PGPASSWORD" ||
				main.Env[2].ValueFrom.Secret.Name != "postgres-sandbox-service" ||
				main.Env[2].ValueFrom.Secret.Key != "password" || main.Env[3].Name != "AGENTPLANE_HISTORY_DATABASE_URL" ||
				main.Env[3].Value != "postgresql://sandbox_service@postgres-rw.agentplane-staging.svc:5432/sandbox_service?default_transaction_read_only=on" ||
				strings.Contains(out.String(), "central-sampler-workload-tls") || strings.Contains(out.String(), "agentplane-workload-ca-bundle") {
				t.Fatalf("preview History access or TLS are wrong:\n%s", out.String())
			}
			wantMounts := []string{"sampler-settings", "health", "control"}
			if tc.apply {
				wantMounts = append(wantMounts, "workload-tls", "workload-trust")
			}
			var mounts []string
			for _, mount := range main.VolumeMounts {
				if !mount.ReadOnly {
					t.Fatalf("writable sampler mount: %+v", mount)
				}
				mounts = append(mounts, mount.Name)
			}
			if !slices.Equal(mounts, wantMounts) {
				t.Fatalf("sampler mounts %v, want %v", mounts, wantMounts)
			}
		})
	}
}

func TestRenderJournalInvalid(t *testing.T) {
	const image = "--sampler-image=" + registry + "central-sampler" + tag
	for _, args := range [][]string{
		{},
		{image},
		{image, "--range=" + session + ":0:1"},
		{image, "--apply", "--all", "--range=" + session + ":0:1"},
		{image, "--apply", "--session=" + session, "--range=aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa:0:1"},
		{image, "--apply"},
		{image, "--all", "--session=" + session},
		{image, "--session=" + session, "--session=" + session},
		{image, "--apply", "--range=" + session + ":0:1", "--range=" + session + ":1:2"},
		{image, "--apply", "--range=" + session + ":1:1"},
		{image, "--apply", "--range=" + session + ":+1:2"},
		{image, "--apply", "--range=" + session + ":0:9223372036854775808"},
		{image, "--apply", "--dry-run", "--range=" + session + ":0:1"},
		{image, "--all", "--recent-tail=4095"},
		{image, "--all", "--recent-tail=2147483648"},
		{image, "--all", "--deadline-seconds=0"},
		{image, "--all", "--disk-max-age=0"},
		{image, "--all", "--backup-reserve-gib=0"},
		{image, "--all", "--backup-reserve-gib=8589934584"},
		{image, "--all", "--bytes-per-second=-1"},
		{"--sampler-image=" + registry + "central-sampler" + tag + "\nargs: []", "--all"},
		{image, "unexpected"},
	} {
		var out bytes.Buffer
		if renderJournal(&out, args) == nil || out.Len() != 0 {
			t.Errorf("rendered %q", args)
		}
	}
}
