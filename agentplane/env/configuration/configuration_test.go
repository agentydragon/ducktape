package configuration

import (
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/env/runtime/codexappserver"
	"github.com/agentydragon/ducktape/agentplane/env/runtime/execution/backend"
	"github.com/agentydragon/ducktape/agentplane/env/runtime/execution/settings"
	"github.com/agentydragon/ducktape/agentplane/env/runtime/supervision"
	"github.com/agentydragon/ducktape/agentplane/protosettings/settingstest"
	"go.uber.org/zap/zapcore"
)

func configurationFixture(t *testing.T) (map[string]any, string, string) {
	t.Helper()
	directory := t.TempDir()
	configPath, launchPath := filepath.Join(directory, "environment-runtime.json"), filepath.Join(directory, "launch.json")
	writeJSONFixture(t, launchPath, map[string]any{"sandbox": map[string]string{"namespace": "test", "name": "sandbox", "uid": "sandbox-uid"}, "bootstrap": "echo initialized"})
	value := map[string]any{
		"environment": map[string]any{"supervision": "pid1"},
		"version":     3, "state_dir": filepath.Join(directory, "state"), "initialization_cwd": directory,
		"control": map[string]any{"listen_address": "127.0.0.1:8090", "security": map[string]any{"mode": "mtls", "tls": map[string]string{
			"cert_file": "/run/test/tls.crt", "key_file": "/run/test/tls.key", "ca_file": "/run/test/ca.crt",
		}}},
		"ingress":                         map[string]string{"target": "history.test:8081", "bearer": "ingress-placeholder"},
		"platform_instructions":           "Test guidance.",
		"environment_runtime_environment": map[string]any{"values": map[string]string{"TOOL_ROUTE": "http://tools.test"}},
		"harness_environment":             map[string]any{"inherit": []string{"PATH", "TOOL_ROUTE"}, "values": map[string]string{"HOME": directory}},
		"codex":                           map[string]any{"binary": "/opt/tools/codex", "base_url": "http://models.test/v1", "token_env": "RUNNER_TEST_PROVIDER_TOKEN"},
	}
	return value, configPath, launchPath
}

func configurationSystemdEnvironment() map[string]any {
	return map[string]any{"supervision": "systemd", "agent_uid": 107, "agent_gid": 107, "block_devices": []string{"/dev/test-workspace"}, "resources": validGuestResources()}
}

func TestConfigurationRequiresExplicitControlSecurity(t *testing.T) {
	t.Setenv("RUNNER_TEST_PROVIDER_TOKEN", "provider-secret")
	for _, test := range []struct {
		name     string
		security map[string]any
		valid    bool
	}{
		{name: "explicit insecure", security: map[string]any{"mode": "insecure"}, valid: true},
		{name: "missing mode", security: map[string]any{}},
		{name: "unknown mode", security: map[string]any{"mode": "automatic"}},
		{name: "mtls without credentials", security: map[string]any{"mode": "mtls"}},
		{name: "insecure with credentials", security: map[string]any{"mode": "insecure", "tls": map[string]string{
			"cert_file": "/run/test/tls.crt", "key_file": "/run/test/tls.key", "ca_file": "/run/test/ca.crt",
		}}},
		{name: "insecure message", security: map[string]any{"insecure": map[string]any{}}, valid: true},
		{name: "mtls message", security: map[string]any{"mtls": map[string]string{
			"cert_file": "/run/test/tls.crt", "key_file": "/run/test/tls.key", "ca_file": "/run/test/ca.crt",
		}}, valid: true},
		{name: "mode beside insecure message", security: map[string]any{"mode": "insecure", "insecure": map[string]any{}}},
		{name: "incomplete mtls message", security: map[string]any{"mtls": map[string]string{"cert_file": "/run/test/tls.crt"}}},
	} {
		t.Run(test.name, func(t *testing.T) {
			value, path, launch := configurationFixture(t)
			value["control"].(map[string]any)["security"] = test.security
			writeJSONFixture(t, path, value)
			_, _, _, err := load(path, launch)
			if (err == nil) != test.valid {
				t.Fatalf("load error = %v, valid = %t", err, test.valid)
			}
		})
	}
}

func TestConfigurationAcceptsModelConfigTarget(t *testing.T) {
	t.Setenv("RUNNER_TEST_PROVIDER_TOKEN", "provider-secret")
	value, path, launch := configurationFixture(t)
	value["model_config_target"] = "127.0.0.1:3130"
	writeJSONFixture(t, path, value)
	if _, _, _, err := load(path, launch); err != nil {
		t.Fatal(err)
	}
}

func TestConfigurationRejectsSVIDProxyPortOutsideRange(t *testing.T) {
	value, path, launch := configurationFixture(t)
	value["ingress"] = map[string]any{"target": "history.test:8081", "svid": map[string]string{
		"server_uri": "spiffe://agentplane/history-ingress", "proxy_address": "[::1]:65536",
	}}
	writeJSONFixture(t, path, value)
	_, _, _, err := load(path, launch)
	if err == nil || err.Error() != "SVID ingress proxy_address must be host:port" {
		t.Fatalf("load error = %v, want the SVID proxy address diagnostic", err)
	}
}

func configurationPodExecutor() map[string]any {
	return map[string]any{
		"url": "ws://127.0.0.1:4501", "placement": backend.PlacementDirect, "implementation": backend.ImplementationNative,
		"owner": map[string]any{"kind": backend.OwnerCompanion, "socket": "/run/test/executor.sock"},
		"shell": map[string]string{"name": "bash", "path": "/bin/bash"},
	}
}

func configurationVMExecutor(environment map[string]any) {
	environment["executor"] = map[string]any{
		"url": "ws://127.0.0.1:4501", "placement": backend.PlacementDirect, "implementation": backend.ImplementationNative,
		"owner": map[string]any{"kind": backend.OwnerSystemd},
		"shell": map[string]string{"name": "bash", "path": "/run/current-system/sw/bin/bash"},
	}
	resources := environment["resources"].(map[string]any)
	resources["executor"] = map[string]any{"cpu_quota_micros": 100000, "memory_max_bytes": 67108864, "pids_max": 128, "read_bps": 52428800, "write_bps": 20971520, "read_iops": 1000, "write_iops": 500}
}

func configurationVMSystemdExecutor(environment map[string]any) {
	configurationVMExecutor(environment)
	environment["executor"].(map[string]any)["placement"] = backend.PlacementSystemd
	resources := environment["resources"].(map[string]any)
	server := resources["executor"].(map[string]any)
	server["memory_max_bytes"] = 33554432
	workload := maps.Clone(server)
	workload["pids_max"] = 127
	resources["executor_workload"] = workload
}

func TestConfigurationExecutorShell(t *testing.T) {
	t.Setenv("RUNNER_TEST_PROVIDER_TOKEN", "provider-secret")
	for _, kind := range []string{"pid1", "systemd"} {
		for _, test := range []struct {
			name, implementation, want string
			shell                      map[string]string
		}{
			{name: "native shell", shell: map[string]string{"name": "zsh", "path": "/bin/zsh"}},
			{name: "missing native shell", want: "requires an executor shell"},
			{name: "relative shell", shell: map[string]string{"name": "bash", "path": "bin/bash"}, want: "environment.executor.shell.path"},
			{name: "unsupported shell", shell: map[string]string{"name": "fish", "path": "/bin/fish"}, want: "environment.executor.shell.name"},
			{name: "upstream discovers its shell", implementation: backend.ImplementationCodex},
			{name: "upstream rejects configured shell", implementation: backend.ImplementationCodex, shell: map[string]string{"name": "bash", "path": "/bin/bash"}, want: "Codex takes none"},
		} {
			t.Run(kind+"/"+test.name, func(t *testing.T) {
				value, path, launch := configurationFixture(t)
				env := map[string]any{"supervision": "pid1", "executor": configurationPodExecutor()}
				if kind == "systemd" {
					env = configurationSystemdEnvironment()
					configurationVMExecutor(env)
				}
				executor := env["executor"].(map[string]any)
				if test.implementation != "" {
					executor["implementation"] = test.implementation
				}
				delete(executor, "shell")
				if test.shell != nil {
					executor["shell"] = test.shell
				}
				value["environment"] = env
				writeJSONFixture(t, path, value)
				config, _, _, err := load(path, launch)
				if test.want != "" {
					if err == nil || !strings.Contains(err.Error(), test.want) {
						t.Fatalf("load error = %v, want %q", err, test.want)
					}
					return
				}
				if err != nil {
					t.Fatal(err)
				}
				got := config.ExecutionBackend.Shell
				if test.shell == nil {
					if got != nil {
						t.Fatalf("unexpected shell %v", got)
					}
				} else if got == nil || got.Name != test.shell["name"] || got.Path != test.shell["path"] {
					t.Fatalf("shell = %v, want %v", got, test.shell)
				}
			})
		}
	}
}

func TestConfigurationVMSystemdExecutorPlacement(t *testing.T) {
	t.Setenv("RUNNER_TEST_PROVIDER_TOKEN", "provider-secret")
	for _, test := range []struct {
		name   string
		update func(executor, resources map[string]any)
		want   string
	}{
		{name: "separate shared workload budget"},
		{"missing workload budget", func(_, resources map[string]any) { delete(resources, "executor_workload") }, "budget must be supplied together"},
		{"direct with workload budget", func(executor, _ map[string]any) { executor["placement"] = backend.PlacementDirect }, "budget must be supplied together"},
		{"Codex with systemd", func(executor, _ map[string]any) {
			executor["implementation"] = backend.ImplementationCodex
			delete(executor, "shell")
		}, "requires a native executor with a systemd owner"},
		{"workload exceeds memory headroom", func(_, resources map[string]any) {
			resources["executor_workload"].(map[string]any)["memory_max_bytes"] = 33554433
		}, "remaining service memory high"},
		{"workload exhausts PID headroom", func(_, resources map[string]any) {
			resources["executor_workload"].(map[string]any)["pids_max"] = 128
		}, "leave room for Environment Runtime"},
		{"workload exceeds CPU capacity", func(_, resources map[string]any) {
			resources["executor_workload"].(map[string]any)["cpu_quota_micros"] = 100001
		}, "fit within Environment Runtime service quota"},
		{"invalid workload I/O", func(_, resources map[string]any) {
			resources["executor_workload"].(map[string]any)["read_iops"] = 0
		}, "executor_workload.read_iops"},
	} {
		t.Run(test.name, func(t *testing.T) {
			value, path, launch := configurationFixture(t)
			env := configurationSystemdEnvironment()
			configurationVMSystemdExecutor(env)
			resources := env["resources"].(map[string]any)
			if test.update != nil {
				test.update(env["executor"].(map[string]any), resources)
			}
			value["environment"] = env
			writeJSONFixture(t, path, value)
			config, _, _, err := load(path, launch)
			if test.want != "" {
				if err == nil || !strings.Contains(err.Error(), test.want) {
					t.Fatalf("load error = %v, want %q", err, test.want)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			budgets := guestResourcesFromMap(t, resources)
			executor := config.ExecutionBackend
			if executor.Owner != backend.OwnerSystemd || executor.Placement != backend.PlacementSystemd || executor.Launcher.AggregateLimits != resourceLimits(budgets.GetExecutor()) {
				t.Fatalf("resolved executor = %+v", executor)
			}
			if workload := executor.WorkloadLauncher; workload == nil || workload.Slice != supervision.CommandSlice || workload.AggregateLimits != resourceLimits(budgets.GetExecutorWorkload()) {
				t.Fatalf("resolved executor workload launcher = %+v", workload)
			}
		})
	}
}

func TestConfigurationExecutorPlacementWireContract(t *testing.T) {
	t.Setenv("RUNNER_TEST_PROVIDER_TOKEN", "provider-secret")
	for _, kind := range []string{"pod", "vm"} {
		for _, test := range []struct {
			name  string
			field map[string]any
			valid bool
		}{
			{name: "missing"},
			{name: "direct", field: map[string]any{"placement": backend.PlacementDirect}, valid: true},
			{name: "null", field: map[string]any{"placement": nil}},
			{name: "empty", field: map[string]any{"placement": ""}},
			{name: "unknown", field: map[string]any{"placement": "unknown"}},
			{name: "systemd without VM workload budget", field: map[string]any{"placement": backend.PlacementSystemd}},
		} {
			t.Run(kind+"/"+test.name, func(t *testing.T) {
				value, path, launch := configurationFixture(t)
				env := value["environment"].(map[string]any)
				if kind == "vm" {
					env = configurationSystemdEnvironment()
					configurationVMExecutor(env)
					delete(env["executor"].(map[string]any), "placement")
				} else {
					env["executor"] = configurationPodExecutor()
					delete(env["executor"].(map[string]any), "placement")
				}
				maps.Copy(env["executor"].(map[string]any), test.field)
				value["environment"] = env
				writeJSONFixture(t, path, value)
				config, _, _, err := load(path, launch)
				if (err == nil) != test.valid {
					t.Fatalf("load returned %v, expected valid = %t", err, test.valid)
				}
				if test.valid && (config.ExecutionBackend.Placement != backend.PlacementDirect || config.ExecutionBackend.WorkloadLauncher != nil) {
					t.Fatalf("resolved direct executor = %+v", config.ExecutionBackend)
				}
			})
		}
	}
}

func TestConfigurationExecutorOwnerWireContract(t *testing.T) {
	t.Setenv("RUNNER_TEST_PROVIDER_TOKEN", "provider-secret")
	companion := map[string]any{"kind": backend.OwnerCompanion, "socket": "/run/test/executor.sock"}
	systemd := map[string]any{"kind": backend.OwnerSystemd}
	for _, test := range []struct {
		name      string
		kind      string
		owner     map[string]any
		placement string
		want      string
	}{
		{name: "missing owner for Pod", kind: "pod", want: "environment.executor.owner"},
		{name: "missing owner for VM", kind: "vm", want: "environment.executor.owner"},
		{name: "unknown owner", kind: "pod", owner: map[string]any{"kind": "automatic"}, want: "environment.executor.owner.kind"},
		{name: "missing companion socket", kind: "pod", owner: map[string]any{"kind": backend.OwnerCompanion}, want: "requires its ownership socket"},
		{name: "relative companion socket", kind: "pod", owner: map[string]any{"kind": backend.OwnerCompanion, "socket": "executor.sock"}, want: "environment.executor.owner.socket"},
		{name: "systemd with socket", kind: "vm", owner: map[string]any{"kind": backend.OwnerSystemd, "socket": "/run/test/executor.sock"}, want: "a systemd owner takes none"},
		{name: "systemd cannot own Pod executor", kind: "pod", owner: systemd, want: "pid1 supervision requires a companion executor owner"},
		{name: "companion cannot own VM executor", kind: "vm", owner: companion, want: "systemd supervision a systemd one"},
		{name: "systemd placement under companion", kind: "pod", owner: companion, placement: backend.PlacementSystemd, want: "requires a native executor with a systemd owner"},
		// CLEANUP(added 2026-12-17): the cases above keep the deprecated kind form until it is reserved.
		{name: "kind beside companion", kind: "pod", owner: map[string]any{"kind": backend.OwnerCompanion, "companion": map[string]any{"socket": "/run/test/executor.sock"}}, want: "environment.executor.owner"},
		{name: "no owner form", kind: "pod", owner: map[string]any{}, want: "environment.executor.owner"},
		{name: "companion message without socket", kind: "pod", owner: map[string]any{"companion": map[string]any{}}, want: "environment.executor.owner.companion.socket"},
		{name: "flat socket beside systemd message", kind: "vm", owner: map[string]any{"systemd": map[string]any{}, "socket": "/run/test/executor.sock"}, want: "a systemd owner takes none"},
		{name: "systemd message cannot own Pod executor", kind: "pod", owner: map[string]any{"systemd": map[string]any{}}, want: "pid1 supervision requires a companion executor owner"},
		{name: "companion message cannot own VM executor", kind: "vm", owner: map[string]any{"companion": map[string]any{"socket": "/run/test/executor.sock"}}, want: "systemd supervision a systemd one"},
		{name: "systemd placement under companion message", kind: "pod", owner: map[string]any{"companion": map[string]any{"socket": "/run/test/executor.sock"}}, placement: backend.PlacementSystemd, want: "requires a native executor with a systemd owner"},
	} {
		t.Run(test.name, func(t *testing.T) {
			value, path, launch := configurationFixture(t)
			env := value["environment"].(map[string]any)
			if test.kind == "vm" {
				env = configurationSystemdEnvironment()
				configurationVMExecutor(env)
			} else {
				env["executor"] = configurationPodExecutor()
			}
			executor := env["executor"].(map[string]any)
			delete(executor, "owner")
			if test.owner != nil {
				executor["owner"] = test.owner
			}
			if test.placement != "" {
				executor["placement"] = test.placement
			}
			value["environment"] = env
			writeJSONFixture(t, path, value)
			_, _, _, err := load(path, launch)
			if err == nil || !strings.Contains(err.Error(), test.want) {
				t.Fatalf("load error = %v, want %q", err, test.want)
			}
		})
	}
}

// CLEANUP(added 2026-12-17): drop the kind forms once kind and socket are reserved.
func TestConfigurationExecutorOwnerOneofReadsLikeTheKindString(t *testing.T) {
	t.Setenv("RUNNER_TEST_PROVIDER_TOKEN", "provider-secret")
	for _, test := range []struct {
		name, kind string
		owner      map[string]any
		want       backend.Owner
		socket     string
	}{
		{name: "companion kind", kind: "pod", owner: map[string]any{"kind": backend.OwnerCompanion, "socket": "/run/test/executor.sock"}, want: backend.OwnerCompanion, socket: "/run/test/executor.sock"},
		{name: "companion message", kind: "pod", owner: map[string]any{"companion": map[string]any{"socket": "/run/test/executor.sock"}}, want: backend.OwnerCompanion, socket: "/run/test/executor.sock"},
		{name: "systemd kind", kind: "vm", owner: map[string]any{"kind": backend.OwnerSystemd}, want: backend.OwnerSystemd},
		{name: "systemd message", kind: "vm", owner: map[string]any{"systemd": map[string]any{}}, want: backend.OwnerSystemd},
	} {
		t.Run(test.name, func(t *testing.T) {
			value, path, launch := configurationFixture(t)
			env := value["environment"].(map[string]any)
			if test.kind == "vm" {
				env = configurationSystemdEnvironment()
				configurationVMExecutor(env)
			} else {
				env["executor"] = configurationPodExecutor()
			}
			env["executor"].(map[string]any)["owner"] = test.owner
			value["environment"] = env
			writeJSONFixture(t, path, value)
			config, _, _, err := load(path, launch)
			if err != nil {
				t.Fatal(err)
			}
			if executor := config.ExecutionBackend; executor.Owner != test.want || executor.ContainerSocket != test.socket {
				t.Fatalf("resolved owner %q socket %q, want %q %q", executor.Owner, executor.ContainerSocket, test.want, test.socket)
			}
		})
	}
}

func TestConfigurationComposesBothIsolationModesWithoutSessionState(t *testing.T) {
	t.Setenv("RUNNER_TEST_PROVIDER_TOKEN", "provider-secret")
	t.Setenv("PATH", "/image/bin")
	t.Setenv("UNDECLARED_SECRET", "must-not-inherit")
	for _, kind := range []string{"pod-local", "pod-executor", "vm-local", "vm-executor"} {
		t.Run(kind, func(t *testing.T) {
			value, path, launchPath := configurationFixture(t)
			switch kind {
			case "pod-executor":
				value["environment"] = map[string]any{"supervision": "pid1", "executor": configurationPodExecutor()}
			case "vm-local", "vm-executor":
				environment := configurationSystemdEnvironment()
				if kind == "vm-executor" {
					configurationVMExecutor(environment)
				}
				value["environment"] = environment
			}
			writeJSONFixture(t, path, value)
			config, ingress, environment, err := load(path, launchPath)
			if err != nil {
				t.Fatal(err)
			}
			if config.SystemdLauncher != nil {
				resources := guestResourcesFromMap(t, value["environment"].(map[string]any)["resources"].(map[string]any))
				if config.SystemdLauncher.AggregateLimits != resourceLimits(resources.GetAggregate()) || config.SystemdLauncher.ProcessLimits != resourceLimits(resources.GetProcess()) {
					t.Fatal("harness limits differ from VM resource policy")
				}
				if executor := resources.GetExecutor(); executor != nil && (config.ExecutionBackend.Launcher.AggregateLimits != resourceLimits(executor) || config.ExecutionBackend.Launcher.ProcessLimits != resourceLimits(executor)) {
					t.Fatal("executor limits differ from VM resource policy")
				}
			}
			wantSupervision := "pid1"
			if config.SystemdLauncher != nil {
				wantSupervision = "systemd"
			}
			if config.Supervision != wantSupervision {
				t.Fatalf("resolved supervision = %q, want %q", config.Supervision, wantSupervision)
			}
			if config.Control.GetListenAddress() != "127.0.0.1:8090" || ingress.GetTarget() != "history.test:8081" {
				t.Fatalf("endpoints = %v %v", config.Control, ingress)
			}
			want := map[string]string{"PATH": "/image/bin", "TOOL_ROUTE": "http://tools.test", "HOME": filepath.Dir(path)}
			if !reflect.DeepEqual(config.HarnessEnvironment, want) {
				t.Fatalf("child environment = %v, want %v", config.HarnessEnvironment, want)
			}
			if environment["TOOL_ROUTE"] != "http://tools.test" || config.Codex.Token != "provider-secret" {
				t.Fatal("environment/provider configuration was not composed")
			}
			if config.PlatformInstructions != "Test guidance." || config.Launch.GetBootstrap() != "echo initialized" {
				t.Fatalf("launch = %+v", config.Launch)
			}
			if config.SessionReconcileConcurrency != DefaultSessionReconcileConcurrency {
				t.Fatalf("session reconcile concurrency = %d, want default %d", config.SessionReconcileConcurrency, DefaultSessionReconcileConcurrency)
			}
			if _, err := os.Stat(config.StateDir); !os.IsNotExist(err) {
				t.Fatalf("configuration opened state: %v", err)
			}
			if (config.ExecutionBackend == nil) != (kind == "pod-local" || kind == "vm-local") || (config.SystemdLauncher != nil) != (kind == "vm-local" || kind == "vm-executor") {
				t.Fatalf("incorrect isolation for %s", kind)
			}
		})
	}
}

func TestConfigurationRejectsInvalidPolicyBeforeEnvironmentChanges(t *testing.T) {
	t.Setenv("RUNNER_TEST_PROVIDER_TOKEN", "provider-secret")
	for _, test := range []struct {
		name   string
		update func(map[string]any)
	}{
		{"zero session reconcile concurrency", func(v map[string]any) { v["session_reconcile_concurrency"] = 0 }},
		{"negative session reconcile concurrency", func(v map[string]any) { v["session_reconcile_concurrency"] = -1 }},
		{"old version", func(v map[string]any) { v["version"] = 2 }},
		{"relative state", func(v map[string]any) { v["state_dir"] = "relative" }},
		{"missing initialization cwd", func(v map[string]any) { delete(v, "initialization_cwd") }},
		{"empty workspace root", func(v map[string]any) { v["workspace_root"] = "" }},
		{"missing listen address", func(v map[string]any) { delete(v["control"].(map[string]any), "listen_address") }},
		{"bad listen address", func(v map[string]any) { v["control"].(map[string]any)["listen_address"] = "host:notaport" }},
		{"missing mTLS material", func(v map[string]any) {
			v["control"].(map[string]any)["security"].(map[string]any)["tls"] = map[string]string{"cert_file": "/run/test/tls.crt", "key_file": "/run/test/tls.key"}
		}},
		{"invalid inherited name", func(v map[string]any) {
			v["harness_environment"] = map[string]any{"inherit": []string{"KEY=value"}}
		}},
		{"empty variable name", func(v map[string]any) {
			v["harness_environment"] = map[string]any{"values": map[string]string{"": "value"}}
		}},
		{"NUL in variable value", func(v map[string]any) {
			v["environment_runtime_environment"] = map[string]any{"values": map[string]string{"TOOL_ROUTE": "a\x00b"}}
		}},
		{"SVID ingress with the insecure message", func(v map[string]any) {
			v["control"].(map[string]any)["security"] = map[string]any{"insecure": map[string]any{}}
			v["ingress"] = map[string]any{"target": "history.test:8081", "svid": map[string]string{
				"server_uri": "spiffe://agentplane/history-ingress", "proxy_address": "127.0.0.1:18080",
			}}
		}},
		{"SVID ingress without mTLS", func(v map[string]any) {
			v["control"].(map[string]any)["security"] = map[string]any{"mode": "insecure"}
			v["ingress"] = map[string]any{"target": "history.test:8081", "svid": map[string]string{
				"server_uri": "spiffe://agentplane/history-ingress", "proxy_address": "127.0.0.1:18080",
			}}
		}},
		{"ingress with bearer and SVID", func(v map[string]any) {
			v["ingress"] = map[string]any{"target": "history.test:8081", "bearer": "placeholder", "svid": map[string]string{
				"server_uri": "spiffe://agentplane/history-ingress", "proxy_address": "127.0.0.1:18080",
			}}
		}},
		{"bad endpoint", func(v map[string]any) {
			v["ingress"] = map[string]string{"target": "host:notaport", "bearer": "placeholder"}
		}},
		{"bad model config endpoint", func(v map[string]any) {
			v["model_config_target"] = "host:notaport"
		}},
		{"partial provider", func(v map[string]any) {
			v["codex"] = map[string]any{"binary": "/opt/codex"}
		}},
		{"missing provider token", func(v map[string]any) { v["codex"].(map[string]any)["token_env"] = "ABSENT_PROVIDER_TOKEN" }},
		{"reserved codex config key", func(v map[string]any) {
			v["codex"].(map[string]any)["config"] = map[string]any{"approval_policy": "on-request"}
		}},
		{"nested codex config value", func(v map[string]any) {
			v["codex"].(map[string]any)["config"] = map[string]any{"a": map[string]any{"b": 1}}
		}},
		{"missing environment", func(v map[string]any) { delete(v, "environment") }},
		{"missing environment supervision", func(v map[string]any) { v["environment"] = map[string]any{} }},
		{"unknown environment supervision", func(v map[string]any) { v["environment"] = map[string]any{"supervision": "unknown"} }},
		{"partial container executor", func(v map[string]any) {
			executor := configurationPodExecutor()
			delete(executor["owner"].(map[string]any), "socket")
			v["environment"] = map[string]any{"supervision": "pid1", "executor": executor}
		}},
		{"VM launcher in Pod", func(v map[string]any) {
			v["environment"] = map[string]any{"supervision": "pid1", "resources": validGuestResources()}
		}},
		{"container executor in VM", func(v map[string]any) {
			env := configurationSystemdEnvironment()
			configurationVMExecutor(env)
			env["executor"].(map[string]any)["owner"] = map[string]any{"kind": backend.OwnerCompanion, "socket": "/test/socket"}
			v["environment"] = env
		}},
		{"executor URL off loopback", func(v map[string]any) {
			executor := configurationPodExecutor()
			executor["url"] = "ws://0.0.0.0:4501"
			v["environment"] = map[string]any{"supervision": "pid1", "executor": executor}
		}},
		{"VM guest without block devices", func(v map[string]any) {
			env := configurationSystemdEnvironment()
			delete(env, "block_devices")
			v["environment"] = env
		}},
		{"VM aggregate exceeds service limits", func(v map[string]any) {
			env := configurationSystemdEnvironment()
			env["resources"].(map[string]any)["aggregate"].(map[string]any)["pids_max"] = 1025
			v["environment"] = env
		}},
		{"VM endpoint without budget", func(v map[string]any) {
			env := configurationSystemdEnvironment()
			configurationVMExecutor(env)
			delete(env["resources"].(map[string]any), "executor")
			v["environment"] = env
		}},
		{"VM budget without endpoint", func(v map[string]any) {
			env := configurationSystemdEnvironment()
			configurationVMExecutor(env)
			delete(env, "executor")
			v["environment"] = env
		}},
		{"VM executor exceeds service headroom", func(v map[string]any) {
			env := configurationSystemdEnvironment()
			configurationVMExecutor(env)
			env["resources"].(map[string]any)["executor"].(map[string]any)["memory_max_bytes"] = 67108865
			v["environment"] = env
		}},
		{"executor without Codex", func(v map[string]any) {
			delete(v, "codex")
			env := configurationSystemdEnvironment()
			configurationVMExecutor(env)
			v["environment"] = env
		}},
		{"manual execution override", func(v map[string]any) {
			v["harness_environment"] = map[string]any{"values": map[string]string{"CODEX_EXEC_SERVER_URL": "ws://127.0.0.1:9999"}}
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Setenv("TOOL_ROUTE", "original")
			value, path, launchPath := configurationFixture(t)
			test.update(value)
			writeJSONFixture(t, path, value)
			if _, _, err := Load(path, launchPath); err == nil {
				t.Fatal("accepted invalid configuration")
			}
			if os.Getenv("TOOL_ROUTE") != "original" {
				t.Fatal("invalid configuration modified process environment")
			}
		})
	}
}

func TestConfigurationUsesExplicitSessionReconcileConcurrency(t *testing.T) {
	t.Setenv("RUNNER_TEST_PROVIDER_TOKEN", "provider-secret")
	value, path, launchPath := configurationFixture(t)
	value["session_reconcile_concurrency"] = 2048
	writeJSONFixture(t, path, value)

	config, _, _, err := load(path, launchPath)
	if err != nil {
		t.Fatal(err)
	}
	if config.SessionReconcileConcurrency != 2048 {
		t.Fatalf("session reconcile concurrency = %d, want 2048", config.SessionReconcileConcurrency)
	}
}

func TestConfigurationResolvesCodexTurnDiffNotifications(t *testing.T) {
	t.Setenv("RUNNER_TEST_PROVIDER_TOKEN", "provider-secret")
	for _, test := range []struct {
		name  string
		value any
		want  bool
	}{
		{name: "omitted"},
		{name: "disabled", value: false},
		{name: "enabled", value: true, want: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			value, path, launch := configurationFixture(t)
			codex := map[string]any{"binary": "/opt/tools/codex", "base_url": "http://models.test/v1", "token_env": "RUNNER_TEST_PROVIDER_TOKEN"}
			if test.value != nil {
				codex["turn_diff_notifications"] = test.value
			}
			value["codex"] = codex
			writeJSONFixture(t, path, value)
			resolved, _, _, err := load(path, launch)
			if err != nil {
				t.Fatal(err)
			}
			if resolved.CodexTurnDiffNotifications != test.want {
				t.Fatalf("turn diff notifications = %t, want %t", resolved.CodexTurnDiffNotifications, test.want)
			}
		})
	}
}

func TestConfigurationResolvesCodexConfig(t *testing.T) {
	t.Setenv("RUNNER_TEST_PROVIDER_TOKEN", "provider-secret")
	value, path, launch := configurationFixture(t)
	value["codex"].(map[string]any)["config"] = map[string]any{"model_providers.agentplane.stream_max_retries": 10, "model_providers.agentplane.request_max_retries": 10}
	writeJSONFixture(t, path, value)
	resolved, _, _, err := load(path, launch)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]any{"model_providers.agentplane.stream_max_retries": float64(10), "model_providers.agentplane.request_max_retries": float64(10)}
	if !reflect.DeepEqual(resolved.CodexConfig, want) {
		t.Fatalf("codex config = %+v, want %+v", resolved.CodexConfig, want)
	}
}

func TestConfigurationResolvesIndependentCodexReadinessWindows(t *testing.T) {
	t.Setenv("RUNNER_TEST_PROVIDER_TOKEN", "provider-secret")
	for _, test := range []struct {
		name      string
		readiness map[string]any
		wantExec  backend.Readiness
		wantApp   codexappserver.Readiness
	}{
		{
			name: "defaults",
			wantExec: backend.Readiness{
				Timeout: 20 * time.Second, ProbeTimeout: 2 * time.Second, ProbeInterval: 100 * time.Millisecond,
			},
			wantApp: codexappserver.Readiness{
				ExecServerDependencyTimeout: 30 * time.Second,
				StartupTimeout:              90 * time.Second,
				InitializeTimeout:           60 * time.Second,
			},
		},
		{
			name:      "partial independent overrides",
			readiness: map[string]any{"exec_server_ready_timeout_ms": 725, "app_server_initialize_timeout_ms": 1337},
			wantExec: backend.Readiness{
				Timeout: 725 * time.Millisecond, ProbeTimeout: 2 * time.Second, ProbeInterval: 100 * time.Millisecond,
			},
			wantApp: codexappserver.Readiness{
				ExecServerDependencyTimeout: 30 * time.Second,
				StartupTimeout:              90 * time.Second,
				InitializeTimeout:           1337 * time.Millisecond,
			},
		},
		{
			name:      "Duration overrides match legacy milliseconds",
			readiness: map[string]any{"exec_server_ready_timeout": "0.725s", "app_server_initialize_timeout": "1337ms"},
			wantExec: backend.Readiness{
				Timeout: 725 * time.Millisecond, ProbeTimeout: 2 * time.Second, ProbeInterval: 100 * time.Millisecond,
			},
			wantApp: codexappserver.Readiness{
				ExecServerDependencyTimeout: 30 * time.Second,
				StartupTimeout:              90 * time.Second,
				InitializeTimeout:           1337 * time.Millisecond,
			},
		},
		{
			name: "every Duration field",
			readiness: map[string]any{
				"exec_server_ready_timeout": "1s", "exec_server_probe_timeout": "1.5s", "exec_server_probe_interval": "250ms",
				"exec_server_dependency_timeout": "3s", "app_server_start_timeout": "4s", "app_server_initialize_timeout": "5s",
			},
			wantExec: backend.Readiness{
				Timeout: time.Second, ProbeTimeout: 1500 * time.Millisecond, ProbeInterval: 250 * time.Millisecond,
			},
			wantApp: codexappserver.Readiness{
				ExecServerDependencyTimeout: 3 * time.Second,
				StartupTimeout:              4 * time.Second,
				InitializeTimeout:           5 * time.Second,
			},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			value, path, launchPath := configurationFixture(t)
			value["environment"] = map[string]any{
				"supervision": "pid1",
				"executor":    configurationPodExecutor(),
			}
			if test.readiness != nil {
				value["codex_readiness"] = test.readiness
			}
			writeJSONFixture(t, path, value)
			resolved, _, _, err := load(path, launchPath)
			if err != nil {
				t.Fatal(err)
			}
			if resolved.ExecutionBackend == nil || resolved.ExecutionBackend.Readiness != test.wantExec {
				t.Fatalf("exec-server readiness = %+v, want %+v", resolved.ExecutionBackend, test.wantExec)
			}
			if resolved.CodexAppServerReadiness != test.wantApp {
				t.Fatalf("app-server readiness = %+v, want %+v", resolved.CodexAppServerReadiness, test.wantApp)
			}
		})
	}
}

func TestConfigurationRejectsInvalidCodexReadinessMilliseconds(t *testing.T) {
	t.Setenv("RUNNER_TEST_PROVIDER_TOKEN", "provider-secret")
	fields := []string{
		"exec_server_ready_timeout_ms",
		"exec_server_probe_timeout_ms",
		"exec_server_probe_interval_ms",
		"exec_server_dependency_timeout_ms",
		"app_server_start_timeout_ms",
		"app_server_initialize_timeout_ms",
	}
	invalidValues := []struct {
		name  string
		value any
	}{
		{name: "zero", value: 0},
		{name: "negative", value: -1},
		{name: "int32 overflow", value: json.Number("2147483648")},
	}
	for _, field := range fields {
		for _, invalid := range invalidValues {
			t.Run(field+"/"+invalid.name, func(t *testing.T) {
				value, path, launchPath := configurationFixture(t)
				value["codex_readiness"] = map[string]any{field: invalid.value}
				writeJSONFixture(t, path, value)
				if _, _, _, err := load(path, launchPath); err == nil {
					t.Fatal("accepted invalid readiness timeout")
				}
			})
		}
	}
}

func TestConfigurationRejectsInvalidCodexReadinessDurations(t *testing.T) {
	t.Setenv("RUNNER_TEST_PROVIDER_TOKEN", "provider-secret")
	for _, test := range []struct {
		name      string
		readiness map[string]any
		rule      string
	}{
		{"both forms", map[string]any{"exec_server_probe_interval": "1s", "exec_server_probe_interval_ms": 1000}, "codex_readiness.exec_server_probe_interval_once"},
		{"zero", map[string]any{"app_server_start_timeout": "0s"}, "duration.gt"},
		{"negative", map[string]any{"exec_server_ready_timeout": "-1s"}, "duration.gt"},
	} {
		t.Run(test.name, func(t *testing.T) {
			value, path, launchPath := configurationFixture(t)
			value["codex_readiness"] = test.readiness
			writeJSONFixture(t, path, value)
			_, _, _, err := load(path, launchPath)
			if rules := settingstest.RuleIDs(t, err); !slices.Contains(rules, test.rule) {
				t.Fatalf("rule IDs %v, want %s", rules, test.rule)
			}
		})
	}
}

func TestConfigurationRejectsLaunchFieldsOutsideControllerContract(t *testing.T) {
	t.Setenv("RUNNER_TEST_PROVIDER_TOKEN", "provider-secret")
	value, path, launchPath := configurationFixture(t)
	writeJSONFixture(t, path, value)
	for _, data := range []string{`{"sandbox":{"namespace":"test","name":"sandbox"}}`, `{"sandbox":{"namespace":"test","name":"sandbox","uid":"uid"},"bootstrap":""}`} {
		var launch any
		if err := json.Unmarshal([]byte(data), &launch); err != nil {
			t.Fatal(err)
		}
		writeJSONFixture(t, launchPath, launch)
		if _, _, _, err := load(path, launchPath); err == nil {
			t.Fatalf("accepted invalid launch %s", data)
		}
	}
}

// A pod restarting on the previous release can read files written for the next one.
func TestConfigurationToleratesUnknownFields(t *testing.T) {
	t.Setenv("RUNNER_TEST_PROVIDER_TOKEN", "provider-secret")
	value, path, launchPath := configurationFixture(t)
	value["unexpected"] = true
	writeJSONFixture(t, path, value)
	writeJSONFixture(t, launchPath, map[string]any{"sandbox": map[string]string{"namespace": "test", "name": "sandbox", "uid": "sandbox-uid"}, "platform_instructions": "override"})
	config, _, _, err := load(path, launchPath)
	if err != nil {
		t.Fatal(err)
	}
	if config.PlatformInstructions != "Test guidance." {
		t.Fatalf("platform instructions = %q", config.PlatformInstructions)
	}
}

func TestConfigurationLogLevel(t *testing.T) {
	t.Setenv("RUNNER_TEST_PROVIDER_TOKEN", "provider-secret")
	for _, test := range []struct {
		name       string
		configured *string
		want       zapcore.Level
		valid      bool
	}{
		{name: "omitted", want: zapcore.InfoLevel, valid: true},
		{name: "debug", configured: new("debug"), want: zapcore.DebugLevel, valid: true},
		{name: "info", configured: new("info"), want: zapcore.InfoLevel, valid: true},
		{name: "warn", configured: new("warn"), want: zapcore.WarnLevel, valid: true},
		{name: "error", configured: new("error"), want: zapcore.ErrorLevel, valid: true},
		{name: "empty", configured: new("")},
		{name: "unknown", configured: new("trace")},
		{name: "fatal", configured: new("fatal")},
	} {
		t.Run(test.name, func(t *testing.T) {
			value, path, launch := configurationFixture(t)
			// CLEANUP(added 2026-12-17): drop the log_level cases once the field is reserved.
			if test.configured != nil {
				value["log_level"] = *test.configured
			}
			writeJSONFixture(t, path, value)
			config, _, _, err := load(path, launch)
			if (err == nil) != test.valid {
				t.Fatalf("load error = %v, valid = %t", err, test.valid)
			}
			if err == nil && config.LogLevel != test.want {
				t.Fatalf("log level = %v, want %v", config.LogLevel, test.want)
			}
		})
	}
}

// CLEANUP(added 2026-12-17): drop the log_level forms once the field is reserved.
func TestRuntimeLogLevelReadsLikeTheDeprecatedString(t *testing.T) {
	t.Setenv("RUNNER_TEST_PROVIDER_TOKEN", "provider-secret")
	for legacy, current := range map[string]string{
		"debug": "LOG_LEVEL_DEBUG", "info": "LOG_LEVEL_INFO", "warn": "LOG_LEVEL_WARNING", "error": "LOG_LEVEL_ERROR",
	} {
		var levels []zapcore.Level
		for key, configured := range map[string]string{"log_level": legacy, "runtime_log_level": current} {
			value, path, launch := configurationFixture(t)
			value[key] = configured
			writeJSONFixture(t, path, value)
			config, _, _, err := load(path, launch)
			if err != nil {
				t.Fatalf("%s %s: %v", key, configured, err)
			}
			levels = append(levels, config.LogLevel)
		}
		if levels[0] != levels[1] {
			t.Errorf("%s and %s read as %v", legacy, current, levels)
		}
	}
	for _, test := range []struct {
		set  map[string]any
		rule string
	}{
		{map[string]any{"log_level": "debug", "runtime_log_level": "LOG_LEVEL_DEBUG"}, "message.oneof"},
		{map[string]any{"runtime_log_level": 99}, "enum.defined_only"},
		{map[string]any{"runtime_log_level": "LOG_LEVEL_UNSPECIFIED"}, "enum.not_in"},
	} {
		value, path, launch := configurationFixture(t)
		maps.Copy(value, test.set)
		writeJSONFixture(t, path, value)
		_, _, _, err := load(path, launch)
		if rules := settingstest.RuleIDs(t, err); !slices.Equal(rules, []string{test.rule}) {
			t.Errorf("%v violated %v, want [%s]", test.set, rules, test.rule)
		}
	}
}

func TestVMExecutionLimits(t *testing.T) {
	t.Setenv("RUNNER_TEST_PROVIDER_TOKEN", "provider-secret")
	value, path, launch := configurationFixture(t)
	env := configurationSystemdEnvironment()
	configurationVMExecutor(env)
	executor := env["executor"].(map[string]any)
	executor["limits"] = map[string]any{"native": map[string]any{"max_sessions": 3}}
	value["environment"] = env
	writeJSONFixture(t, path, value)
	config, _, _, err := load(path, launch)
	if err != nil {
		t.Fatal(err)
	}
	if limits, err := settings.Parse(config.ExecutionBackend.LimitsJSON); err != nil || limits.Native.MaxSessions != 3 {
		t.Fatalf("limits = %q, error %v", config.ExecutionBackend.LimitsJSON, err)
	}
	executor["limits"] = map[string]any{"native": map[string]any{"session_retention_seconds": 90, "process_retention_seconds": 5}}
	writeJSONFixture(t, path, value)
	legacy, _, _, err := load(path, launch)
	if err != nil {
		t.Fatal(err)
	}
	executor["limits"] = map[string]any{"native": map[string]any{"session_retention": "90s", "process_retention": "5s"}}
	writeJSONFixture(t, path, value)
	current, _, _, err := load(path, launch)
	if err != nil {
		t.Fatal(err)
	}
	// The executor still reads *_seconds, so both forms must hand it the same bytes.
	if current.ExecutionBackend.LimitsJSON != legacy.ExecutionBackend.LimitsJSON {
		t.Fatalf("Duration limits JSON %q, legacy %q", current.ExecutionBackend.LimitsJSON, legacy.ExecutionBackend.LimitsJSON)
	}
	for _, invalid := range []struct {
		native map[string]any
		rule   string
	}{
		{map[string]any{"session_retention": "90s", "session_retention_seconds": 90}, "native_execution_limits.session_retention_once"},
		{map[string]any{"process_retention": "1.5s"}, "native_execution_limits.process_retention_whole_seconds"},
		{map[string]any{"session_retention": "0s"}, "duration.gt_lte"},
	} {
		executor["limits"] = map[string]any{"native": invalid.native}
		writeJSONFixture(t, path, value)
		_, _, _, err := load(path, launch)
		if rules := settingstest.RuleIDs(t, err); !slices.Contains(rules, invalid.rule) {
			t.Fatalf("limits %v: rule IDs %v, want %s", invalid.native, rules, invalid.rule)
		}
	}
	shell := executor["shell"]
	executor["implementation"] = "codex"
	delete(executor, "shell")
	writeJSONFixture(t, path, value)
	if _, _, _, err := load(path, launch); err == nil {
		t.Fatal("accepted native limits with Codex backend")
	}
	executor["implementation"] = "native"
	executor["shell"] = shell
	executor["limits"] = map[string]any{"native": map[string]any{"max_sessions": 0}}
	writeJSONFixture(t, path, value)
	if _, _, _, err := load(path, launch); err == nil {
		t.Fatal("accepted invalid limit")
	}
}

func TestLaunchHarnessStorePin(t *testing.T) {
	t.Setenv("RUNNER_TEST_PROVIDER_TOKEN", "provider-secret")
	value, path, launch := configurationFixture(t)
	writeJSONFixture(t, path, value)
	for _, uid := range []string{"00000000-0000-4000-8000-000000000001", "", "replacement-name"} {
		if err := os.WriteFile(launch+".harness-store-uid", []byte(uid), 0600); err != nil {
			t.Fatal(err)
		}
		config, _, _, err := load(path, launch)
		if len(uid) == 36 {
			if err != nil || config.HarnessStoreUID != uid {
				t.Fatalf("store UID %q, error %v", config.HarnessStoreUID, err)
			}
		} else if err == nil {
			t.Fatalf("invalid store UID %q accepted", uid)
		}
	}
}

func TestConfigurationReadsUnquoted64BitIntegers(t *testing.T) {
	t.Setenv("RUNNER_TEST_PROVIDER_TOKEN", "provider-secret")
	value, path, _ := configurationFixture(t)
	env := configurationSystemdEnvironment()
	const guestMemory = 8 << 30
	env["resources"].(map[string]any)["guest_memory_bytes"] = guestMemory
	value["environment"] = env
	writeJSONFixture(t, path, value)
	if raw, err := os.ReadFile(path); err != nil || !strings.Contains(string(raw), `"guest_memory_bytes":8589934592`) {
		t.Fatalf("fixture must hold an unquoted number: %s, %v", raw, err)
	}
	config, err := readConfiguration(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := config.GetEnvironment().GetResources().GetGuestMemoryBytes(); got != guestMemory {
		t.Fatalf("guest_memory_bytes = %d", got)
	}
}
