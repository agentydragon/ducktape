package testsupport

import (
	"time"

	"github.com/agentydragon/ducktape/agentplane/code_mode/codemodepb"
	"github.com/agentydragon/ducktape/agentplane/identity/auth/listener/listenerconfig"
	"github.com/agentydragon/ducktape/agentplane/postgres/background/backgroundconfig"
	backoffpb "github.com/agentydragon/ducktape/agentplane/proto/backoff"
	"github.com/agentydragon/ducktape/agentplane/proto/databasepool"
	"github.com/agentydragon/ducktape/agentplane/sampler/samplerconfig"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/durationpb"
)

// Settings returns a fresh configuration with one Responses model and a local executor.
func Settings() *samplerconfig.Settings {
	return WithRequiredLimits(&samplerconfig.Settings{
		DatabasePool: &databasepool.DatabasePool{MaxOpen: proto.Int32(28), MaxIdle: proto.Int32(16)},
		Models:       map[string]*samplerconfig.Model{"test-model": ResponsesModel()},
		Connections: map[string]*samplerconfig.Connection{
			"provider": {BaseUrl: proto.String("https://model.invalid"), Auth: BearerAuth("test-credential")},
		},
		Rpc:                  rpcListener(),
		PlatformInstructions: proto.String("Fixture Agentplane guidance."),
		ExecutorInherit:      proto.String("all"),
		ExecutorCodex:        proto.String("/fixture/codex"), Logs: proto.String("/fixture/logs"),
		Executor: &samplerconfig.Settings_InsecureLocaltestDirectExecutor{
			InsecureLocaltestDirectExecutor: &samplerconfig.DirectExecutor{Target: proto.String("127.0.0.1:4501")},
		},
		MaxLiveSessions: proto.Int32(2), RpcTimeout: durationpb.New(10 * time.Second), Lease: durationpb.New(time.Minute),
		BackgroundMigrations: &backgroundconfig.Runner{
			Lease: durationpb.New(time.Minute), LockTimeout: durationpb.New(time.Second), BatchDelay: durationpb.New(0),
			PassDelay: durationpb.New(0), Poll: durationpb.New(time.Second), MaxRetainedWalBytes: proto.Int64(1 << 30),
			StatusInterval: durationpb.New(time.Second),
		},
	})
}

// WithRequiredLimits sets each required timeout, retry setting, buffer limit and tool budget config leaves unset,
// so a test that builds Settings by hand states only the limits it is about. database_operation_timeout takes config's rpc_timeout.
func WithRequiredLimits(config *samplerconfig.Settings) *samplerconfig.Settings {
	for timeout, value := range map[**durationpb.Duration]time.Duration{
		&config.SetupScriptTimeout: time.Hour, &config.EffectJournalTimeout: 5 * time.Second,
		&config.ExecutorCleanupTimeout: 5 * time.Second, &config.InterruptCleanupTimeout: 15 * time.Second,
		&config.HistoryExportTimeout: 30 * time.Second, &config.CodeModeMaxYieldTime: 5 * time.Minute,
		&config.ExecutorInitializeTimeout: 30 * time.Second, &config.ExecutorReconnectTimeout: 2 * time.Minute,
		&config.ProviderResponseHeaderTimeout: 2 * time.Minute, &config.ProviderIdleTimeout: 10 * time.Minute,
		&config.ShutdownDrainTimeout: 40 * time.Second, &config.ShutdownBudget: 55 * time.Second,
		&config.ProviderProgressLeaseCoalescing: 30 * time.Second, &config.ProviderRetryWindow: 10 * time.Minute,
		&config.DatabaseOperationTimeout: config.GetRpcTimeout().AsDuration(),
	} {
		if *timeout == nil {
			*timeout = durationpb.New(value)
		}
	}
	if config.SetupExecutorRetry == nil {
		config.SetupExecutorRetry = &backoffpb.ExponentialBackoff{
			Initial: durationpb.New(time.Second), Max: durationpb.New(time.Second), MaxAttempts: proto.Int32(0),
		}
	}
	if config.ProviderRetry == nil {
		config.ProviderRetry = &backoffpb.ExponentialBackoff{
			Initial: durationpb.New(time.Second), Max: durationpb.New(30 * time.Second), Multiplier: proto.Float32(2),
		}
	}
	if config.ToolBudgets == nil {
		config.ToolBudgets = &samplerconfig.ToolBudgets{
			ForegroundYieldMs: proto.Int32(30_000), BackgroundYieldMs: proto.Int32(300_000),
			ViewImageBytes: proto.Int32(32 << 20), PromptImageInputBytes: proto.Int32(1 << 30),
			CodeModeDefaultOutputTokens: proto.Int32(10_000),
		}
	}
	if config.BufferLimits == nil {
		config.BufferLimits = &samplerconfig.BufferLimits{
			ContentWorkingSetBytes:   proto.Int32(1 << 20),
			ContentWorkingSetEntries: proto.Int32(1024),
		}
	}
	return config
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

// WithCodeModePoolLimits supplies the limits needed by fixtures that construct a serving Sampler.
func WithCodeModePoolLimits(config *samplerconfig.Settings) *samplerconfig.Settings {
	config.CodeModePoolReader = &samplerconfig.CodeModePoolReaderLimits{
		RecoveryBatch: proto.Int32(4), MaxEventWindow: proto.Int32(8),
	}
	config.CodeModePoolCalls = &samplerconfig.CodeModePoolCallLimits{
		MaxInFlight: proto.Int32(4), RescanInterval: durationpb.New(time.Second),
	}
	config.CodeModeCellLimits = &codemodepb.CellLimits{
		HeapBytes: 16 << 20, ExternalBytes: 1 << 20, RunTime: durationpb.New(time.Minute),
		UnreadOutputBytes: 512, StoreValueBytes: 64, StoreSessionKeys: 4, StoreSessionBytes: 128, CallResultBytes: 512,
	}
	return config
}
