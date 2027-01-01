package configuration

import (
	"encoding/json"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/env/envconfig"
	"github.com/agentydragon/ducktape/agentplane/env/runtime/codexappserver"
	"github.com/agentydragon/ducktape/agentplane/env/runtime/execution/backend"
	"github.com/agentydragon/ducktape/agentplane/env/runtime/execution/testing/limitstest"
	"github.com/agentydragon/ducktape/agentplane/env/runtime/supervision"
	"github.com/agentydragon/ducktape/agentplane/protosettings/settingstest"
	"go.uber.org/zap/zapcore"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/durationpb"
)

func writeLaunchFixture(t *testing.T, path string, launch *envconfig.Launch) {
	t.Helper()
	data, err := proto.Marshal(launch)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
}

func configurationFixture(t *testing.T) (map[string]any, string, string) {
	t.Helper()
	directory := t.TempDir()
	configPath, launchPath := filepath.Join(directory, "environment-runtime.json"), filepath.Join(directory, "launch.pb")
	writeLaunchFixture(t, launchPath, &envconfig.Launch{
		Environment: &envconfig.EnvironmentIdentity{ControlUri: proto.String("spiffe://agentplane/test/environment/current"), Name: proto.String("environment"), Uid: proto.String("environment-uid")},
	})
	value := map[string]any{
		"environment": map[string]any{"supervision": "pid1"},
		"version":     3, "state_dir": filepath.Join(directory, "state"),
		"control": map[string]any{"listen_address": "127.0.0.1:8090", "security": map[string]any{"mtls": map[string]string{
			"cert_file": "/run/test/tls.crt", "key_file": "/run/test/tls.key", "ca_file": "/run/test/ca.crt",
		}}},
		"ingress":                         map[string]string{"target": "history.test:8081", "bearer": "ingress-placeholder"},
		"platform_instructions":           "Test guidance.",
		"environment_runtime_environment": map[string]any{"values": map[string]string{"TOOL_ROUTE": "http://tools.test"}},
		"process_environment":             map[string]any{},
		"harness_environment":             map[string]any{"inherit": []string{"PATH", "TOOL_ROUTE"}, "values": map[string]string{"HOME": directory}},
		"codex":                           map[string]any{"binary": "/opt/tools/codex", "base_url": "http://models.test/v1", "token_env": "RUNNER_TEST_PROVIDER_TOKEN"},
		"deadlines":                       map[string]any{"session_startup": "90s", "command_startup": "30s", "command_message": "5s", "command_fence": "90s", "session_watch_write_timeout": "10s"},
	}
	value["codex_readiness"] = map[string]any{"executor_dependency_timeout": "30s", "app_server_start_timeout": "90s", "app_server_initialize_timeout": "60s"}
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
		{name: "insecure", security: map[string]any{"insecure": map[string]any{}}, valid: true},
		{name: "mtls", security: map[string]any{"mtls": map[string]string{
			"cert_file": "/run/test/tls.crt", "key_file": "/run/test/tls.key", "ca_file": "/run/test/ca.crt",
		}}, valid: true},
		{name: "missing transport", security: map[string]any{}},
		{name: "mtls without credentials", security: map[string]any{"mtls": map[string]any{}}},
		{name: "incomplete mtls", security: map[string]any{"mtls": map[string]string{"cert_file": "/run/test/tls.crt"}}},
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

func configuredExecutionLimits() json.RawMessage {
	// Encode the typed fixture as the same YAML-compatible JSON that the chart writes.
	data, err := (protojson.MarshalOptions{UseProtoNames: true}).Marshal(limitstest.Execution())
	if err != nil {
		panic(err)
	}
	return data
}

func configurationPodExecutor() map[string]any {
	return map[string]any{
		"url": "ws://127.0.0.1:4501", "placement": backend.PlacementDirect,
		"owner":                                map[string]any{"companion": map[string]any{"socket": "/run/test/executor.sock"}},
		"shell":                                map[string]string{"name": "bash", "path": "/bin/bash"},
		"transport":                            configurationExecutorTransport(),
		"readiness":                            map[string]any{"ready_timeout": "20s", "probe_timeout": "2s", "probe_interval": "0.100s"},
		"health":                               map[string]any{"failure_window": "10s", "probe_timeout": "3s"},
		"shutdown":                             map[string]any{"fence_timeout": "90s", "stop_grace": "5s"},
		"limits":                               configuredExecutionLimits(),
		"max_open_connections":                 17,
		"max_outstanding_calls_per_connection": 23,
	}
}

func configurationExecutorTransport() map[string]any {
	return map[string]any{"native_send_timeout": "10s"}
}

func configurationVMExecutor(environment map[string]any) {
	environment["executor"] = map[string]any{
		"url": "ws://127.0.0.1:4501", "placement": backend.PlacementDirect,
		"owner":                                map[string]any{"systemd": map[string]any{}},
		"shell":                                map[string]string{"name": "bash", "path": "/run/current-system/sw/bin/bash"},
		"transport":                            configurationExecutorTransport(),
		"readiness":                            map[string]any{"ready_timeout": "20s", "probe_timeout": "2s", "probe_interval": "0.100s"},
		"health":                               map[string]any{"failure_window": "10s", "probe_timeout": "3s"},
		"shutdown":                             map[string]any{"fence_timeout": "90s", "stop_grace": "5s"},
		"limits":                               configuredExecutionLimits(),
		"max_open_connections":                 17,
		"max_outstanding_calls_per_connection": 23,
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
			name, want string
			shell      map[string]string
		}{
			{name: "native shell", shell: map[string]string{"name": "zsh", "path": "/bin/zsh"}},
			{name: "missing shell", want: "environment.executor.shell"},
			{name: "relative shell", shell: map[string]string{"name": "bash", "path": "bin/bash"}, want: "environment.executor.shell.path"},
			{name: "unsupported shell", shell: map[string]string{"name": "fish", "path": "/bin/fish"}, want: "environment.executor.shell.name"},
		} {
			t.Run(kind+"/"+test.name, func(t *testing.T) {
				value, path, launch := configurationFixture(t)
				env := map[string]any{"supervision": "pid1", "executor": configurationPodExecutor()}
				if kind == "systemd" {
					env = configurationSystemdEnvironment()
					configurationVMExecutor(env)
				}
				executor := env["executor"].(map[string]any)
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
				if got == nil || got.Name != test.shell["name"] || got.Path != test.shell["path"] {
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
	companion := map[string]any{"companion": map[string]any{"socket": "/run/test/executor.sock"}}
	systemd := map[string]any{"systemd": map[string]any{}}
	for _, test := range []struct {
		name      string
		kind      string
		owner     map[string]any
		placement string
		want      string
	}{
		{name: "missing owner for Pod", kind: "pod", want: "environment.executor.owner"},
		{name: "missing owner for VM", kind: "vm", want: "environment.executor.owner"},
		{name: "no owner form", kind: "pod", owner: map[string]any{}, want: "environment.executor.owner"},
		{name: "companion without socket", kind: "pod", owner: map[string]any{"companion": map[string]any{}}, want: "environment.executor.owner.companion.socket"},
		{name: "relative companion socket", kind: "pod", owner: map[string]any{"companion": map[string]any{"socket": "executor.sock"}}, want: "environment.executor.owner.companion.socket"},
		{name: "systemd cannot own Pod executor", kind: "pod", owner: systemd, want: "pid1 supervision requires a companion executor owner"},
		{name: "companion cannot own VM executor", kind: "vm", owner: companion, want: "systemd supervision a systemd one"},
		{name: "systemd placement under companion", kind: "pod", owner: companion, placement: backend.PlacementSystemd, want: "executor.systemd_placement"},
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

func TestConfigurationExecutorOwnerResolves(t *testing.T) {
	t.Setenv("RUNNER_TEST_PROVIDER_TOKEN", "provider-secret")
	for _, test := range []struct {
		name, kind string
		owner      map[string]any
		want       backend.Owner
		socket     string
	}{
		{name: "companion message", kind: "pod", owner: map[string]any{"companion": map[string]any{"socket": "/run/test/executor.sock"}}, want: backend.OwnerCompanion, socket: "/run/test/executor.sock"},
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

func TestProcessEnvironment(t *testing.T) {
	t.Setenv("RUNNER_TEST_PROVIDER_TOKEN", "provider-secret")
	t.Setenv("TEST_INHERITED", "ambient")
	t.Setenv("TEST_OMITTED", "ambient")
	value, path, launchPath := configurationFixture(t)
	writeJSONFixture(t, path, value)
	config, _, _, err := load(path, launchPath)
	if err != nil || len(config.ProcessEnvironment) != 0 {
		t.Fatalf("empty process_environment: %v, %v", config.ProcessEnvironment, err)
	}
	value["process_environment"] = map[string]any{
		"inherit": []string{"TEST_INHERITED", "TOOL_ROUTE"},
		"values":  map[string]string{"TEST_LITERAL": "configured"},
	}
	writeJSONFixture(t, path, value)
	config, _, _, err = load(path, launchPath)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"TEST_INHERITED": "ambient", "TOOL_ROUTE": "http://tools.test", "TEST_LITERAL": "configured"}
	if !reflect.DeepEqual(config.ProcessEnvironment, want) {
		t.Fatalf("process environment = %v, want %v", config.ProcessEnvironment, want)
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
			if config.PlatformInstructions != "Test guidance." || config.Launch.GetEnvironment().GetUid() != "environment-uid" {
				t.Fatalf("launch = %+v", config.Launch)
			}
			if config.SessionReconcileConcurrency != DefaultSessionReconcileConcurrency {
				t.Fatalf("session reconcile concurrency = %d, want default %d", config.SessionReconcileConcurrency, DefaultSessionReconcileConcurrency)
			}
			if _, err := os.Stat(config.StateDir); !os.IsNotExist(err) {
				t.Fatalf("configuration opened %s: %v", config.StateDir, err)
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
		{"missing process environment", func(v map[string]any) { delete(v, "process_environment") }},
		{"old version", func(v map[string]any) { v["version"] = 2 }},
		{"relative state", func(v map[string]any) { v["state_dir"] = "relative" }},
		{"empty workspace root", func(v map[string]any) { v["workspace_root"] = "" }},
		{"missing listen address", func(v map[string]any) { delete(v["control"].(map[string]any), "listen_address") }},
		{"bad listen address", func(v map[string]any) { v["control"].(map[string]any)["listen_address"] = "host:notaport" }},
		{"missing mTLS material", func(v map[string]any) {
			v["control"].(map[string]any)["security"].(map[string]any)["tls"] = map[string]string{"cert_file": "/run/test/tls.crt", "key_file": "/run/test/tls.key"}
		}},
		{"overlapping process variables", func(v map[string]any) {
			v["process_environment"] = map[string]any{"inherit": []string{"TEST_DUPLICATE"}, "values": map[string]string{"TEST_DUPLICATE": "test"}}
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
			delete(executor["owner"].(map[string]any)["companion"].(map[string]any), "socket")
			v["environment"] = map[string]any{"supervision": "pid1", "executor": executor}
		}},
		{"VM launcher in Pod", func(v map[string]any) {
			v["environment"] = map[string]any{"supervision": "pid1", "resources": validGuestResources()}
		}},
		{"container executor in VM", func(v map[string]any) {
			env := configurationSystemdEnvironment()
			configurationVMExecutor(env)
			env["executor"].(map[string]any)["owner"] = map[string]any{"companion": map[string]any{"socket": "/test/socket"}}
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

func TestRuntimeDeadlines(t *testing.T) {
	t.Setenv("RUNNER_TEST_PROVIDER_TOKEN", "provider-secret")
	value, path, launch := configurationFixture(t)
	value["environment"] = map[string]any{"supervision": "pid1", "executor": configurationPodExecutor()}
	check := func(session, watch time.Duration, commands supervision.CommandTimeouts) {
		t.Helper()
		writeJSONFixture(t, path, value)
		got, _, _, err := load(path, launch)
		if err != nil {
			t.Fatal(err)
		}
		if got.SessionWatchWriteTimeout != watch {
			t.Fatalf("session watch write timeout %v, want %v", got.SessionWatchWriteTimeout, watch)
		}
		if got.SessionStartupTimeout != session || got.ExecutionBackend.CommandTimeouts != commands {
			t.Fatalf("session startup %v, commands %+v", got.SessionStartupTimeout, got.ExecutionBackend.CommandTimeouts)
		}
	}
	check(90*time.Second, 10*time.Second, supervision.CommandTimeouts{Startup: 30 * time.Second, Message: 5 * time.Second, Fence: 90 * time.Second})
	delete(value, "deadlines")
	writeJSONFixture(t, path, value)
	if _, _, _, err := load(path, launch); err == nil {
		t.Error("accepted a configuration without deadlines")
	}
	deadlines := map[string]any{
		"session_startup": "110s", "command_startup": "40s", "command_message": "250ms", "command_fence": "150s",
		"session_watch_write_timeout": "50ms",
	}
	value["deadlines"] = deadlines
	check(110*time.Second, 50*time.Millisecond, supervision.CommandTimeouts{Startup: 40 * time.Second, Message: 250 * time.Millisecond, Fence: 150 * time.Second})
	for key, original := range deadlines {
		for _, invalid := range []any{"0s", "-1s", "9223372037s", "invalid", nil} {
			deadlines[key] = invalid
			writeJSONFixture(t, path, value)
			if _, _, _, err := load(path, launch); err == nil {
				t.Errorf("accepted %s=%v", key, invalid)
			}
		}
		deadlines[key] = original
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

func TestConfigurationResolvesExecutorLifecyclePolicy(t *testing.T) {
	t.Setenv("RUNNER_TEST_PROVIDER_TOKEN", "provider-secret")
	value, path, launch := configurationFixture(t)
	executor := configurationPodExecutor()
	executor["readiness"] = map[string]any{"ready_timeout": "9s", "probe_timeout": "1s", "probe_interval": "0.200s"}
	executor["health"] = map[string]any{"failure_window": "11s", "probe_timeout": "2s"}
	executor["shutdown"] = map[string]any{"fence_timeout": "72s", "stop_grace": "4s"}
	value["environment"] = map[string]any{"supervision": "pid1", "executor": executor}
	value["codex_readiness"] = map[string]any{
		"executor_dependency_timeout": "12s",
		"app_server_start_timeout":    "7s", "app_server_initialize_timeout": "6s",
	}
	writeJSONFixture(t, path, value)
	resolved, _, _, err := load(path, launch)
	if err != nil {
		t.Fatal(err)
	}
	got := resolved.ExecutionBackend
	if want := (backend.Readiness{Timeout: 9 * time.Second, ProbeTimeout: time.Second, ProbeInterval: 200 * time.Millisecond}); got.Readiness != want {
		t.Errorf("readiness = %+v, want %+v", got.Readiness, want)
	}
	if want := (backend.HealthPolicy{FailureWindow: 11 * time.Second, ProbeTimeout: 2 * time.Second}); got.Health != want {
		t.Errorf("health = %+v, want %+v", got.Health, want)
	}
	if want := (backend.ShutdownPolicy{FenceTimeout: 72 * time.Second, StopGrace: 4 * time.Second}); got.Shutdown != want {
		t.Errorf("shutdown = %+v, want %+v", got.Shutdown, want)
	}
	if want := (codexappserver.Readiness{ExecutorDependencyTimeout: 12 * time.Second, StartupTimeout: 7 * time.Second, InitializeTimeout: 6 * time.Second}); resolved.CodexAppServerReadiness != want {
		t.Errorf("app-server readiness = %+v, want %+v", resolved.CodexAppServerReadiness, want)
	}
	executor["shutdown"].(map[string]any)["stop_grace"] = "24s"
	writeJSONFixture(t, path, value)
	if _, _, _, err := load(path, launch); !slices.Contains(settingstest.RuleIDs(t, err), "executor_shutdown.stop_grace") {
		t.Fatalf("out-of-budget stop grace error = %v", err)
	}
}

func TestConfigurationValidatesExecutorLifecycleRelationships(t *testing.T) {
	t.Setenv("RUNNER_TEST_PROVIDER_TOKEN", "provider-secret")
	for _, test := range []struct{ block, field, value, rule string }{
		{"readiness", "probe_timeout", "20.000000001s", "executor_readiness.probe_timeout"},
		{"readiness", "probe_timeout", "20s", ""},
		{"shutdown", "stop_grace", "30s", "executor_shutdown.stop_grace"},
		{"shutdown", "stop_grace", "29.999999999s", ""},
	} {
		t.Run(test.block+"_"+test.value, func(t *testing.T) {
			value, path, launch := configurationFixture(t)
			executor := configurationPodExecutor()
			executor[test.block].(map[string]any)[test.field] = test.value
			value["environment"] = map[string]any{"supervision": "pid1", "executor": executor}
			writeJSONFixture(t, path, value)
			_, _, _, err := load(path, launch)
			if test.rule == "" {
				if err != nil {
					t.Fatalf("valid boundary rejected: %v", err)
				}
			} else if rules := settingstest.RuleIDs(t, err); !slices.Contains(rules, test.rule) {
				t.Fatalf("rule IDs %v, want %s", rules, test.rule)
			}
		})
	}
}

func TestConfigurationRequiresExecutorAndCodexLifecycleSettings(t *testing.T) {
	t.Setenv("RUNNER_TEST_PROVIDER_TOKEN", "provider-secret")
	for _, key := range []string{"readiness", "health", "shutdown", "codex_readiness", "executor_dependency_timeout", "app_server_start_timeout", "app_server_initialize_timeout"} {
		t.Run(key, func(t *testing.T) {
			value, path, launch := configurationFixture(t)
			executor := configurationPodExecutor()
			value["environment"] = map[string]any{"supervision": "pid1", "executor": executor}
			switch key {
			case "readiness", "health", "shutdown":
				delete(executor, key)
			case "codex_readiness":
				delete(value, key)
			default:
				delete(value["codex_readiness"].(map[string]any), key)
			}
			writeJSONFixture(t, path, value)
			_, _, _, err := load(path, launch)
			if err == nil || !strings.Contains(err.Error(), key) {
				t.Fatalf("omitting %s: got %v, want a validation failure naming the missing setting", key, err)
			}
		})
	}
}

func TestConfigurationAcceptsClaudeWithoutCodexReadiness(t *testing.T) {
	t.Setenv("RUNNER_TEST_PROVIDER_TOKEN", "provider-secret")
	value, path, launch := configurationFixture(t)
	delete(value, "codex")
	delete(value, "codex_readiness")
	value["claude"] = map[string]any{"binary": "/opt/test/claude", "base_url": "http://models.test/v1", "token_env": "RUNNER_TEST_PROVIDER_TOKEN"}
	writeJSONFixture(t, path, value)
	if _, _, _, err := load(path, launch); err != nil {
		t.Fatalf("Claude-only configuration requires Codex settings: %v", err)
	}
}

func TestConfigurationRequiresEnvironmentUID(t *testing.T) {
	t.Setenv("RUNNER_TEST_PROVIDER_TOKEN", "provider-secret")
	value, path, launchPath := configurationFixture(t)
	writeJSONFixture(t, path, value)
	writeLaunchFixture(t, launchPath, &envconfig.Launch{
		Environment: &envconfig.EnvironmentIdentity{ControlUri: proto.String("spiffe://agentplane/test/environment/current"), Name: proto.String("environment")},
	})
	if _, _, _, err := load(path, launchPath); err == nil {
		t.Fatal("accepted a launch without an Environment UID")
	}
}

func TestConfigurationDiscardsRetiredLaunchScript(t *testing.T) {
	t.Setenv("RUNNER_TEST_PROVIDER_TOKEN", "provider-secret")
	value, path, launchPath := configurationFixture(t)
	writeJSONFixture(t, path, value)
	var launch envconfig.Launch
	if err := loadLaunch(launchPath, &launch); err != nil {
		t.Fatal(err)
	}
	// A mounted launch.pb from an old controller can still carry field 3.
	launch.ProtoReflect().SetUnknown([]byte{0x1a, 0x01, ':'})
	writeLaunchFixture(t, launchPath, &launch)
	config, _, _, err := load(path, launchPath)
	if err != nil {
		t.Fatal(err)
	}
	if config.Launch.GetEnvironment().GetUid() != "environment-uid" || len(config.Launch.ProtoReflect().GetUnknown()) != 0 {
		t.Fatalf("loaded launch = %v", config.Launch)
	}
}

// A pod restarting on the previous release can read files written for the next one.
func TestConfigurationToleratesUnknownFields(t *testing.T) {
	t.Setenv("RUNNER_TEST_PROVIDER_TOKEN", "provider-secret")
	value, path, launchPath := configurationFixture(t)
	value["unexpected"] = true
	writeJSONFixture(t, path, value)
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
		configured string
		want       zapcore.Level
	}{
		{"", zapcore.InfoLevel},
		{"LOG_LEVEL_DEBUG", zapcore.DebugLevel},
		{"LOG_LEVEL_INFO", zapcore.InfoLevel},
		{"LOG_LEVEL_WARNING", zapcore.WarnLevel},
		{"LOG_LEVEL_ERROR", zapcore.ErrorLevel},
	} {
		value, path, launch := configurationFixture(t)
		if test.configured != "" {
			value["runtime_log_level"] = test.configured
		}
		writeJSONFixture(t, path, value)
		config, _, _, err := load(path, launch)
		if err != nil {
			t.Fatalf("%q: %v", test.configured, err)
		}
		if config.LogLevel != test.want {
			t.Errorf("%q: log level = %v, want %v", test.configured, config.LogLevel, test.want)
		}
	}
	for configured, rule := range map[any]string{99: "enum.defined_only", "LOG_LEVEL_UNSPECIFIED": "enum.not_in"} {
		value, path, launch := configurationFixture(t)
		value["runtime_log_level"] = configured
		writeJSONFixture(t, path, value)
		_, _, _, err := load(path, launch)
		if rules := settingstest.RuleIDs(t, err); !slices.Equal(rules, []string{rule}) {
			t.Errorf("runtime_log_level %v violated %v, want [%s]", configured, rules, rule)
		}
	}
}

func TestExecutorTransport(t *testing.T) {
	t.Setenv("RUNNER_TEST_PROVIDER_TOKEN", "provider-secret")
	value, path, launch := configurationFixture(t)
	executor := configurationPodExecutor()
	value["environment"] = map[string]any{"supervision": "pid1", "executor": executor}
	check := func(want backend.Transport) {
		t.Helper()
		writeJSONFixture(t, path, value)
		config, _, _, err := load(path, launch)
		if err != nil {
			t.Fatal(err)
		}
		if got := config.ExecutionBackend.Transport; got != want {
			t.Fatalf("transport %+v, want %+v", got, want)
		}
	}
	check(backend.Transport{NativeSendTimeout: 10 * time.Second})
	delete(executor, "transport")
	writeJSONFixture(t, path, value)
	if _, _, _, err := load(path, launch); err == nil {
		t.Error("accepted an executor without transport")
	}
	policy := map[string]any{"native_send_timeout": "100ms"}
	executor["transport"] = policy
	check(backend.Transport{NativeSendTimeout: 100 * time.Millisecond})
	for _, bad := range []any{nil, "0s", "-1s", "2147483648s"} {
		policy["native_send_timeout"] = bad
		writeJSONFixture(t, path, value)
		if _, _, _, err := load(path, launch); err == nil {
			t.Errorf("accepted native_send_timeout=%v", bad)
		}
	}
}

func TestExecutorConnectionLimit(t *testing.T) {
	t.Setenv("RUNNER_TEST_PROVIDER_TOKEN", "provider-secret")
	value, path, launch := configurationFixture(t)
	executor := configurationPodExecutor()
	value["environment"] = map[string]any{"supervision": "pid1", "executor": executor}
	for _, tc := range []struct {
		limit any
		want  int
	}{{nil, 0}, {5, 5}, {0, 0}, {-1, 0}} {
		if tc.limit == nil {
			delete(executor, "max_open_connections")
		} else {
			executor["max_open_connections"] = tc.limit
		}
		writeJSONFixture(t, path, value)
		config, _, _, err := load(path, launch)
		if tc.want == 0 {
			if err == nil {
				t.Errorf("accepted invalid limit %v", tc.limit)
			}
		} else if err != nil || config.ExecutionBackend.MaxOpenConnections != tc.want {
			t.Errorf("limit %v: got %+v, %v; want %d", tc.limit, config.ExecutionBackend, err, tc.want)
		}
	}
}

func TestExecutorOutstandingCallLimit(t *testing.T) {
	t.Setenv("RUNNER_TEST_PROVIDER_TOKEN", "provider-secret")
	value, path, launch := configurationFixture(t)
	executor := configurationPodExecutor()
	executor["max_open_connections"] = 5
	value["environment"] = map[string]any{"supervision": "pid1", "executor": executor}
	for _, tc := range []struct {
		limit any
		want  int
	}{{nil, 0}, {2, 2}, {0, 0}, {-1, 0}} {
		if tc.limit == nil {
			delete(executor, "max_outstanding_calls_per_connection")
		} else {
			executor["max_outstanding_calls_per_connection"] = tc.limit
		}
		writeJSONFixture(t, path, value)
		config, _, _, err := load(path, launch)
		if tc.want == 0 {
			want := "int32.gt"
			if tc.limit == nil {
				want = "required"
			}
			if rules := settingstest.RuleIDs(t, err); !slices.Equal(rules, []string{want}) {
				t.Errorf("limit %v violated %v, want %s", tc.limit, rules, want)
			}
		} else if err != nil || config.ExecutionBackend.MaxOutstandingCallsPerConnection != tc.want || config.ExecutionBackend.MaxOpenConnections != 5 {
			t.Errorf("limit %v: got %+v, %v; want %d calls and 5 connections", tc.limit, config.ExecutionBackend, err, tc.want)
		}
	}
}

func TestVMExecutionLimits(t *testing.T) {
	t.Setenv("RUNNER_TEST_PROVIDER_TOKEN", "provider-secret")
	value, path, launch := configurationFixture(t)
	env := configurationSystemdEnvironment()
	configurationVMExecutor(env)
	executor := env["executor"].(map[string]any)
	value["environment"] = env
	limits := limitstest.Execution()
	limits.Native.MaxSessions = new(int32(3))
	limits.Native.SessionRetention = durationpb.New(90 * time.Second)
	limits.Native.ProcessRetention = durationpb.New(5 * time.Second)
	save := func(limits *envconfig.ExecutionLimits) {
		t.Helper()
		data, err := (protojson.MarshalOptions{UseProtoNames: true}).Marshal(limits)
		if err != nil {
			t.Fatal(err)
		}
		executor["limits"] = json.RawMessage(data)
		writeJSONFixture(t, path, value)
	}
	save(limits)
	config, _, _, err := load(path, launch)
	if err != nil {
		t.Fatal(err)
	}
	if got := config.ExecutionBackend.Limits; !proto.Equal(got, limits) {
		t.Fatalf("execution limits = %v, want %v", got, limits)
	}
	old := proto.CloneOf(limits)
	old.Native.UnaryProcesses, old.Native.ProcessService = old.Native.ProcessService, nil
	save(old)
	config, _, _, err = load(path, launch)
	if err != nil || !proto.Equal(config.ExecutionBackend.Limits, old) {
		t.Fatalf("previous setting: execution limits = %v, error = %v", config.ExecutionBackend, err)
	}
	for _, invalid := range []struct {
		name   string
		change func(*envconfig.ExecutionLimits)
		rule   string
	}{
		{"fractional retention", func(p *envconfig.ExecutionLimits) {
			p.Native.ProcessRetention = durationpb.New(1500 * time.Millisecond)
		}, "native_execution_limits.process_retention_whole_seconds"},
		{"zero retention", func(p *envconfig.ExecutionLimits) { p.Native.SessionRetention = durationpb.New(0) }, "duration.gt_lte"},
		{"zero max sessions", func(p *envconfig.ExecutionLimits) { p.Native.MaxSessions = new(int32(0)) }, "int32.gt"},
		{"missing environment policy", func(p *envconfig.ExecutionLimits) { p.Native.EnvironmentPolicy = nil }, "required"},
		{"missing core", func(p *envconfig.ExecutionLimits) { p.Native.EnvironmentPolicy.Core = nil }, "required"},
		{"missing restricted", func(p *envconfig.ExecutionLimits) { p.Native.EnvironmentPolicy.Restricted = nil }, "required"},
		{"missing retention", func(p *envconfig.ExecutionLimits) { p.Native.SessionRetention = nil }, "required"},
		{"missing codex limit", func(p *envconfig.ExecutionLimits) { p.Codex.MaxOpenFiles = nil }, "required"},
		{"missing codex block", func(p *envconfig.ExecutionLimits) { p.Codex = nil }, "required"},
		{"missing ProcessService limits", func(p *envconfig.ExecutionLimits) { p.Native.ProcessService = nil }, "native_execution_limits.process_service_required"},
		{"both ProcessService limit names", func(p *envconfig.ExecutionLimits) { p.Native.UnaryProcesses = proto.CloneOf(p.Native.ProcessService) }, "native_execution_limits.process_service_required"},
		{"missing ProcessService retention", func(p *envconfig.ExecutionLimits) { p.Native.ProcessService.Retention = nil }, "required"},
		{"missing retention under previous name", func(p *envconfig.ExecutionLimits) {
			p.Native.UnaryProcesses, p.Native.ProcessService = p.Native.ProcessService, nil
			p.Native.UnaryProcesses.Retention = nil
		}, "required"},
		{"missing ProcessService wait", func(p *envconfig.ExecutionLimits) { p.Native.ProcessService.MaxWait = nil }, "required"},
		{"zero ProcessService retention", func(p *envconfig.ExecutionLimits) {
			p.Native.ProcessService.Retention = durationpb.New(0)
		}, "duration.gt_lte"},
		{"zero ProcessService idle timeout", func(p *envconfig.ExecutionLimits) {
			p.Native.ProcessService.MaxIdleTimeout = durationpb.New(0)
		}, "duration.gt_lte"},
		{"ProcessService start wait above maximum", func(p *envconfig.ExecutionLimits) {
			p.Native.ProcessService.StartWait = durationpb.New(p.Native.ProcessService.MaxWait.AsDuration() + time.Nanosecond)
		}, "process_service_limits.start_wait"},
		{"ProcessService page exceeds native read", func(p *envconfig.ExecutionLimits) {
			p.Native.ProcessService.MaxOutputBytes = new(p.Native.GetMaxReadBytes() + 1)
		}, "native_execution_limits.process_service_read_budget"},
	} {
		t.Run(invalid.name, func(t *testing.T) {
			bad := proto.CloneOf(limits)
			invalid.change(bad)
			save(bad)
			_, _, _, err := load(path, launch)
			if rules := settingstest.RuleIDs(t, err); !slices.Contains(rules, invalid.rule) {
				t.Fatalf("rule IDs %v, want %s", rules, invalid.rule)
			}
		})
	}
	delete(executor, "limits")
	writeJSONFixture(t, path, value)
	_, _, _, err = load(path, launch)
	if rules := settingstest.RuleIDs(t, err); !slices.Contains(rules, "required") {
		t.Fatalf("missing limits: rule IDs %v, want required", rules)
	}
}

func TestLaunchBinaryHarnessStorePin(t *testing.T) {
	t.Setenv("RUNNER_TEST_PROVIDER_TOKEN", "provider-secret")
	value, path, launchPath := configurationFixture(t)
	writeJSONFixture(t, path, value)
	var launch envconfig.Launch
	if err := loadLaunch(launchPath, &launch); err != nil {
		t.Fatal(err)
	}
	const uid = "00000000-0000-4000-8000-000000000001"
	launch.HarnessStoreUid = proto.String(uid)
	writeLaunchFixture(t, launchPath, &launch)
	config, _, _, err := load(path, launchPath)
	if err != nil || config.HarnessStoreUID != uid {
		t.Fatalf("binary pin without sidecar: %q, %v", config.HarnessStoreUID, err)
	}
	if err := os.WriteFile(filepath.Join(filepath.Dir(launchPath), "launch.json.harness-store-uid"), []byte("00000000-0000-4000-8000-000000000002"), 0600); err != nil {
		t.Fatal(err)
	}
	config, _, _, err = load(path, launchPath)
	if err != nil || config.HarnessStoreUID != uid {
		t.Fatalf("binary pin must remain authoritative when the retired sidecar exists: %q, %v", config.HarnessStoreUID, err)
	}
	launch.HarnessStoreUid = proto.String("00000000-0000-4000-8000-000000000002")
	writeLaunchFixture(t, launchPath, &launch)
	if _, _, _, err := load(path, launchPath); err != nil {
		t.Fatalf("valid binary pin rejected with stale sidecar present: %v", err)
	}
	launch.HarnessStoreUid = proto.String("invalid")
	writeLaunchFixture(t, launchPath, &launch)
	if _, _, _, err := load(path, launchPath); err == nil {
		t.Fatal("accepted malformed pin")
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

func TestLaunchReadsExistingControllerIdentity(t *testing.T) {
	// Launch field 1 from before the rename: name (2), UID (3), control URI (4).
	const uri = "spiffe://agentplane/test/worker/current"
	const payload = "\x0a\x36\x12\x06worker\x1a\x03uid\x22\x27" + uri
	path := filepath.Join(t.TempDir(), "launch.pb")
	if err := os.WriteFile(path, []byte(payload), 0o600); err != nil {
		t.Fatal(err)
	}
	var launch envconfig.Launch
	if err := loadLaunch(path, &launch); err != nil {
		t.Fatal(err)
	}
	got := launch.GetEnvironment()
	if got.GetName() != "worker" || got.GetUid() != "uid" || got.GetControlUri() != uri {
		t.Fatalf("decoded identity: %v", got)
	}
}

func TestLaunchRequiresBinaryPayload(t *testing.T) {
	_, _, binary := configurationFixture(t)
	launch := new(envconfig.Launch)
	if err := loadLaunch(binary, launch); err != nil || launch.GetEnvironment().GetUid() != "environment-uid" {
		t.Fatalf("binary launch: %v %v", launch, err)
	}
	legacy := strings.TrimSuffix(binary, ".pb") + ".json"
	writeJSONFixture(t, legacy, map[string]any{"sandbox": map[string]string{"namespace": "test", "name": "sandbox", "uid": "uid"}})
	if err := loadLaunch(legacy, launch); err == nil {
		t.Fatal("accepted the retired launch.json path alias")
	}
	if err := os.WriteFile(binary, []byte{0xff}, 0600); err != nil {
		t.Fatal(err)
	}
	if err := loadLaunch(binary, launch); err == nil {
		t.Fatal("invalid launch.pb was accepted")
	}
	if err := os.Remove(binary); err != nil {
		t.Fatal(err)
	}
	if err := loadLaunch(binary, launch); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("missing binary should fail: %v", err)
	}
}

func TestLaunchRequiresControlURI(t *testing.T) {
	_, _, path := configurationFixture(t)
	const uri = "spiffe://agentplane/test/environment/current"
	for _, tc := range []struct {
		name    string
		pin     *string
		unknown []byte
		want    bool
	}{
		{name: "missing"},
		{name: "empty", pin: proto.String("")},
		{name: "malformed", pin: proto.String("spiffe://agentplane/sessions")},
		{name: "wrong name", pin: proto.String("spiffe://agentplane/test/other/current")},
		// Retired Environment field 1 encoded the registration namespace.
		{name: "namespace only", unknown: []byte("\x0a\x04test")},
		{name: "redundant namespace", pin: proto.String(uri), unknown: []byte("\x0a\x04test")},
		{name: "conflicting namespace", pin: proto.String(uri), unknown: []byte("\x0a\x05other")},
		{name: "future field", pin: proto.String(uri), unknown: []byte("\x2a\x01x"), want: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			environment := &envconfig.EnvironmentIdentity{Name: proto.String("environment"), Uid: proto.String("uid"), ControlUri: tc.pin}
			environment.ProtoReflect().SetUnknown(tc.unknown)
			writeLaunchFixture(t, path, &envconfig.Launch{Environment: environment})
			var launch envconfig.Launch
			if err := loadLaunch(path, &launch); (err == nil) != tc.want {
				t.Fatalf("loadLaunch() = %v, want success %t", err, tc.want)
			}
		})
	}
}

func TestLaunchPinsControlCredential(t *testing.T) {
	const uri = "spiffe://agentplane/backend/runner/current"
	for _, tc := range []struct {
		name, pin, actual string
		want              bool
	}{
		{"exact", uri, uri, true},
		{"missing pin", "", uri, false},
		{"different registration", uri, "spiffe://agentplane/other/runner/current", false},
		{"rotated credential", uri, "spiffe://agentplane/backend/runner/replaced", false},
		{"wrong launch name", "spiffe://agentplane/backend/another/current", "spiffe://agentplane/backend/another/current", false},
		{"non-workload", "spiffe://agentplane/sessions", "spiffe://agentplane/sessions", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			launch := &envconfig.EnvironmentIdentity{Name: proto.String("runner"), Uid: proto.String("uid"), ControlUri: proto.String(tc.pin)}
			if err := ValidateControlURI(launch, tc.actual); (err == nil) != tc.want {
				t.Fatalf("ValidateControlURI() = %v, want success %t", err, tc.want)
			}
		})
	}
}
