package session

import (
	"time"

	"github.com/agentydragon/ducktape/agentplane/identity/auth/listener/listenerconfig"
	samplersettings "github.com/agentydragon/ducktape/agentplane/sampler/internal/settings"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/testsupport"
	"github.com/agentydragon/ducktape/agentplane/sampler/samplerconfig"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/durationpb"
)

func fixtureSettings() samplersettings.Settings {
	return samplersettings.Settings{Settings: &samplerconfig.Settings{
		EnvironmentNamespace: proto.String("fixture"),
		Models: map[string]*samplerconfig.Model{"test-model": {
			Connection: proto.String("provider"), ProviderModel: proto.String("test-model"), Api: proto.String("responses"),
			Responses: &samplerconfig.Responses{ApiDialect: samplerconfig.ResponsesDialect_RESPONSES_DIALECT_LITE.Enum()}, ExecToolEncoding: samplerconfig.ExecEncoding_EXEC_ENCODING_FREEFORM.Enum(), ReasoningEfforts: []string{"", "high"},
		}},
		Connections: map[string]*samplerconfig.Connection{"provider": {
			BaseUrl: proto.String("https://model.invalid"), Auth: testsupport.BearerAuth("test-credential"),
		}},
		Rpc: &listenerconfig.Listener{
			ListenAddress: proto.String("127.0.0.1:8083"),
			Tls:           &listenerconfig.TLS{CertFile: proto.String("/fixture/tls.crt"), KeyFile: proto.String("/fixture/tls.key")},
			Spiffe:        &listenerconfig.SpiffeAuth{CaFile: proto.String("/fixture/ca.crt")},
		},
		PlatformInstructions: proto.String("Fixture Agentplane guidance."),
		CodeModeHost:         proto.String("/fixture/host"), ExecutorCodex: proto.String("/fixture/codex"), Logs: proto.String("/fixture/logs"),
		Executor:        &samplerconfig.Settings_InsecureLocaltestDirectExecutor{InsecureLocaltestDirectExecutor: &samplerconfig.DirectExecutor{Target: proto.String("127.0.0.1:4501")}},
		MaxLiveSessions: proto.Int32(2), RpcTimeout: durationpb.New(10 * time.Second), Lease: durationpb.New(60 * time.Second),
		JournalCodeModeFrames: proto.Bool(false),
	}}
}
