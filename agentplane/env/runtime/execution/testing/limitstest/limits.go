// Package limitstest provides complete execution policies for Go test fixtures.
package limitstest

import (
	"time"

	"github.com/agentydragon/ducktape/agentplane/env/envconfig"
	"google.golang.org/protobuf/types/known/durationpb"
)

func Execution() *envconfig.ExecutionLimits {
	return &envconfig.ExecutionLimits{Native: Native(), Codex: Codex()}
}

func Native() *envconfig.NativeExecutionLimits {
	return &envconfig.NativeExecutionLimits{
		EnvironmentPolicy: &envconfig.NativeEnvironmentPolicy{
			Core:       &envconfig.NativeEnvironmentPolicy_Names{Names: []string{"TEST_CORE"}},
			Restricted: &envconfig.NativeEnvironmentPolicy_Names{Names: []string{"TEST_RESTRICTED"}},
		},
		MaxSessions:                   new(int32(256)),
		MaxProcessesPerSession:        new(int32(512)),
		MaxFilesPerSession:            new(int32(128)),
		MaxWritesPerProcess:           new(int32(4_096)),
		MaxProcesses:                  new(int32(1_024)),
		MaxOutputBytesPerProcess:      new(int32(1_048_576)),
		MaxOutputBytes:                new(int32(134_217_728)),
		MaxWrites:                     new(int32(65_536)),
		MaxReadBytes:                  new(int32(1_048_576)),
		MaxStdinQueueBytesPerProcess:  new(int32(4_194_304)),
		MaxStdinQueueBytes:            new(int32(67_108_864)),
		MaxStdinQueueChunksPerProcess: new(int32(128)),
		SessionRetention:              durationpb.New(time.Hour),
		ProcessRetention:              durationpb.New(30 * time.Second),
		ProcessService: &envconfig.ProcessServiceLimits{
			StartWait:      durationpb.New(500 * time.Millisecond),
			MaxWait:        durationpb.New(5 * time.Second),
			MaxIdleTimeout: durationpb.New(time.Minute),
			MaxOutputBytes: new(int32(8_192)),
			Retention:      durationpb.New(2 * time.Minute),
		},
	}
}

func Codex() *envconfig.CodexProtocolLimits {
	return &envconfig.CodexProtocolLimits{
		MaxMessageBytes:         new(int32(16_777_216)),
		MaxConcurrentRequests:   new(int32(64)),
		MaxOpenFiles:            new(int32(128)),
		MaxBufferedHttpBytes:    new(int32(8_388_608)),
		MaxWalkDepth:            new(int32(64)),
		MaxWalkDirectories:      new(int32(10_000)),
		MaxWalkEntries:          new(int32(50_000)),
		MaxWalkResponseBytes:    new(int32(4_194_304)),
		MaxDiscoveryRoots:       new(int32(128)),
		MaxDiscoveryDepth:       new(int32(6)),
		MaxDiscoveryDirectories: new(int32(2_000)),
		MaxDiscoveryEntries:     new(int32(20_000)),
		MaxDiscoveryFileBytes:   new(int32(1_048_576)),
		MaxDiscoveryBundleBytes: new(int32(16_777_216)),
		MaxReadFileBytes:        new(int32(536_870_912)),
		MaxReadDirectoryEntries: new(int32(50_000)),
	}
}
