package main

import (
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/env/envconfig"
	"github.com/agentydragon/ducktape/agentplane/env/runtime/execution/backend"
	"google.golang.org/protobuf/types/known/durationpb"
)

func TestExecutionLimitsStartup(t *testing.T) {
	configured := &envconfig.ExecutionLimits{
		Native: &envconfig.NativeExecutionLimits{
			MaxSessions:      new(int32(3)),
			ProcessRetention: durationpb.New(5 * time.Second),
		},
		Codex: &envconfig.CodexProtocolLimits{MaxMessageBytes: new(int32(2 << 20))},
	}
	parseCommand := func(limits *envconfig.ExecutionLimits) (*envconfig.ExecutionLimits, error) {
		t.Helper()
		command, err := backend.Command("/test/bin/executor", "ws://127.0.0.1:4501", limits, nil)
		if err != nil {
			t.Fatal(err)
		}
		if len(command) != 6 || command[4] != "--limits-proto" {
			t.Fatalf("unexpected launch command: %q", command)
		}
		return decodeLimits(command[5])
	}
	received, err := parseCommand(configured)
	if err != nil {
		t.Fatal(err)
	}
	native, codex := received.GetNative(), received.GetCodex()
	if native.GetMaxSessions() != 3 || native.GetProcessRetention().AsDuration() != 5*time.Second ||
		native.GetMaxProcesses() != 1024 || codex.GetMaxMessageBytes() != 2<<20 || codex.GetMaxConcurrentRequests() != 64 {
		t.Fatalf("startup limits = %v; did not preserve configured limits and omitted-field defaults", received)
	}
	configured.Codex.MaxMessageBytes = new(int32(0))
	if _, err := parseCommand(configured); err == nil {
		t.Fatal("startup accepted an explicit zero limit")
	}
}
