// Package settingstest builds Action Service settings around the part a test is about, as the service decodes and
// checks its settings file.
package settingstest

import (
	"crypto/ecdh"
	"crypto/rand"
	"crypto/x509"
	"encoding/base64"
	"encoding/pem"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/action_service/actionconfig"
	"github.com/agentydragon/ducktape/agentplane/action_service/api/action_servicepb"
	"github.com/agentydragon/ducktape/agentplane/identity/auth/listener/listenerconfig"
	"github.com/agentydragon/ducktape/agentplane/net/peertls/peertlsconfig"
	"github.com/agentydragon/ducktape/agentplane/postgres/background/backgroundconfig"
	"github.com/agentydragon/ducktape/agentplane/proto/databasepool"
	"github.com/agentydragon/ducktape/agentplane/protosettings"
	"google.golang.org/protobuf/types/known/durationpb"
)

func DatabasePool() *databasepool.DatabasePool {
	return &databasepool.DatabasePool{MaxOpen: new(int32(6)), MaxIdle: new(int32(4))}
}

func WorkerTiming() *actionconfig.WorkerTiming {
	return &actionconfig.WorkerTiming{
		Lease: durationpb.New(30 * time.Second), Sweep: durationpb.New(5 * time.Second),
		ExecutorHeartbeat: durationpb.New(10 * time.Second), ExecutorHealthTimeout: durationpb.New(45 * time.Second),
		Drain: durationpb.New(20 * time.Second), Stop: durationpb.New(5 * time.Second),
	}
}

// PolicyNamespace is the settings' policy_namespace unless an orchestration_v1 group names another.
const PolicyNamespace = "test-agentplane"

// ActionGroups decodes document, an `action_groups` mapping in YAML or JSON, as the service decodes its settings file,
// with profiles as `execution_profiles`. It completes the settings a catalog doesn't need, including the peers and
// policy_namespace an orchestration_v1 group requires, and checks config.proto's rules.
func ActionGroups(document string, profiles map[string]*actionconfig.ExecutionProfile) (*actionconfig.Settings, error) {
	settings := &actionconfig.Settings{}
	indented := "action_groups:\n  " + strings.ReplaceAll(strings.TrimSpace(document), "\n", "\n  ") + "\n"
	file, err := os.CreateTemp("", "settingstest-*.yaml")
	if err != nil {
		return nil, err
	}
	defer os.Remove(file.Name())
	if _, err := file.WriteString(indented); err != nil {
		return nil, errors.Join(err, file.Close())
	}
	if err := file.Close(); err != nil {
		return nil, err
	}
	if err := protosettings.Decode(file.Name(), settings); err != nil {
		return nil, err
	}
	settings.ExecutionProfiles = profiles
	settings.BackgroundMigrations = BackgroundMigrations()
	settings.DatabasePool = DatabasePool()
	settings.WorkerTiming = WorkerTiming()
	settings.Rpc = &listenerconfig.Listener{
		ListenAddress: new("127.0.0.1:0"),
		Tls:           &listenerconfig.TLS{CertFile: new("/test/actions.crt"), KeyFile: new("/test/actions.key")},
		Spiffe:        &listenerconfig.SpiffeAuth{CaFile: new("/test/workload-ca.crt")},
	}
	settings.PolicyService = &peertlsconfig.PolicyServicePeer{Target: new("test-policy-controller:8443"), Tls: svid("policy-controller")}
	settings.PolicyNamespace = new(PolicyNamespace)
	for _, group := range settings.GetActionGroups() {
		if executor := group.GetExecutor(); executor.GetExecutorKind() == action_servicepb.ExecutorKind_EXECUTOR_KIND_ORCHESTRATION_V1 {
			settings.PolicyNamespace = new(executor.GetNamespace())
			settings.SessionDispatcher = peer("test-sessions:8080", "session-dispatcher")
		}
	}
	return settings, protosettings.Validate(settings)
}

func svid(server string) *peertlsconfig.ClientTLS {
	return &peertlsconfig.ClientTLS{
		CaFile: new("/test/workload-ca.crt"), ServerUri: new("spiffe://agentplane/" + server),
		CertFile: new("/test/actions.crt"), KeyFile: new("/test/actions.key"), ClientUri: new("spiffe://agentplane/actions"),
	}
}

func peer(target, server string) *actionconfig.ServicePeer {
	return &actionconfig.ServicePeer{Target: new(target), RequestTimeout: durationpb.New(5 * time.Second), Tls: svid(server)}
}

// WebPush returns fresh settings, the configured PKCS #8 PEM, and the public key a browser subscribes with.
func WebPush(t testing.TB) (*actionconfig.WebPush, string, string) {
	t.Helper()
	private, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.MarshalPKCS8PrivateKey(private)
	if err != nil {
		t.Fatal(err)
	}
	settings := &actionconfig.WebPush{
		Subject: new("mailto:test-vapid@agentplane.test"), PublicBaseUrl: new("https://app.test/"), AllowedPushHosts: []string{"push.test"},
	}
	return settings, string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der})),
		base64.RawURLEncoding.EncodeToString(private.PublicKey().Bytes())
}

// BackgroundMigrations configures the runner on a test database.
func BackgroundMigrations() *backgroundconfig.Runner {
	return &backgroundconfig.Runner{
		Lease: durationpb.New(time.Minute), LockTimeout: durationpb.New(time.Second),
		BatchDelay: durationpb.New(0), PassDelay: durationpb.New(0), Poll: durationpb.New(time.Second),
		MaxRetainedWalBytes: new(int64(1 << 30)), StatusInterval: durationpb.New(time.Second),
	}
}
