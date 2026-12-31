package main

import (
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/env/envconfig"
	"github.com/agentydragon/ducktape/agentplane/env/runtime/execution/backend"
	"github.com/agentydragon/ducktape/agentplane/env/runtime/execution/testing/limitstest"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/durationpb"
)

func TestExecutionLimitsStartup(t *testing.T) {
	configured := limitstest.Execution()
	configured.Native.MaxSessions = new(int32(3))
	configured.Native.ProcessRetention = durationpb.New(5 * time.Second)
	configured.Codex.MaxMessageBytes = new(int32(2 << 20))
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
	if !proto.Equal(received, configured) {
		t.Fatalf("startup limits = %v, want %v", received, configured)
	}
	if _, err := decodeLimits(""); err == nil {
		t.Fatal("startup accepted omitted limits")
	}
	missing := proto.CloneOf(configured)
	missing.Native.MaxSessions = nil
	if _, err := parseCommand(missing); err == nil {
		t.Fatal("startup accepted an omitted field")
	}
	configured.Codex.MaxMessageBytes = new(int32(0))
	if _, err := parseCommand(configured); err == nil {
		t.Fatal("startup accepted an explicit zero limit")
	}
}
