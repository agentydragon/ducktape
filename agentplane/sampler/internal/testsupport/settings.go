package testsupport

import (
	"time"

	"github.com/agentydragon/ducktape/agentplane/identity/auth/listener/listenerconfig"
	"github.com/agentydragon/ducktape/agentplane/postgres/background/backgroundconfig"
	"github.com/agentydragon/ducktape/agentplane/proto/databasepool"
	"github.com/agentydragon/ducktape/agentplane/sampler/samplerconfig"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/durationpb"
)

// Settings returns a fresh configuration with one Responses model and a local executor.
func Settings() *samplerconfig.Settings {
	return &samplerconfig.Settings{
		DatabasePool: &databasepool.DatabasePool{MaxOpen: proto.Int32(28), MaxIdle: proto.Int32(16)},
		Models:       map[string]*samplerconfig.Model{"test-model": ResponsesModel()},
		Connections: map[string]*samplerconfig.Connection{
			"provider": {BaseUrl: proto.String("https://model.invalid"), Auth: BearerAuth("test-credential")},
		},
		Rpc:                  rpcListener(),
		PlatformInstructions: proto.String("Fixture Agentplane guidance."),
		CodeModeHost:         proto.String("/fixture/host"), ExecutorCodex: proto.String("/fixture/codex"), Logs: proto.String("/fixture/logs"),
		Executor: &samplerconfig.Settings_InsecureLocaltestDirectExecutor{
			InsecureLocaltestDirectExecutor: &samplerconfig.DirectExecutor{Target: proto.String("127.0.0.1:4501")},
		},
		MaxLiveSessions: proto.Int32(2), RpcTimeout: durationpb.New(10 * time.Second), Lease: durationpb.New(time.Minute),
		ToolBudgets: &samplerconfig.ToolBudgets{
			ForegroundYieldMs: proto.Int32(30_000), BackgroundYieldMs: proto.Int32(300_000),
			ViewImageBytes: proto.Int32(32 << 20), PromptImageInputBytes: proto.Int32(1 << 30),
		},
		BufferLimits: &samplerconfig.BufferLimits{
			CodeModeJournalQueueEvents: proto.Int32(256),
			ContentWorkingSetBytes:     proto.Int32(1 << 20),
			ContentWorkingSetEntries:   proto.Int32(1024),
		},
		JournalCodeModeFrames: proto.Bool(false),
		BackgroundMigrations: &backgroundconfig.Runner{
			Lease: durationpb.New(time.Minute), LockTimeout: durationpb.New(time.Second), BatchDelay: durationpb.New(0),
			PassDelay: durationpb.New(0), Poll: durationpb.New(time.Second), MaxRetainedWalBytes: proto.Int64(1 << 30),
			StatusInterval: durationpb.New(time.Second),
		},
	}
}

func rpcListener() *listenerconfig.Listener {
	return &listenerconfig.Listener{
		ListenAddress: proto.String("127.0.0.1:8083"),
		Tls:           &listenerconfig.TLS{CertFile: proto.String("/fixture/tls.crt"), KeyFile: proto.String("/fixture/tls.key")},
		Spiffe:        &listenerconfig.SpiffeAuth{CaFile: proto.String("/fixture/ca.crt")},
	}
}

func ResponsesModel() *samplerconfig.Model {
	return &samplerconfig.Model{
		Connection: proto.String("provider"), ProviderModel: proto.String("test-model"), Api: proto.String("responses"),
		Responses:        &samplerconfig.Responses{ApiDialect: samplerconfig.ResponsesDialect_RESPONSES_DIALECT_LITE.Enum()},
		ExecToolEncoding: samplerconfig.ExecEncoding_EXEC_ENCODING_FREEFORM.Enum(),
		ReasoningEfforts: []string{"", "high"},
	}
}
