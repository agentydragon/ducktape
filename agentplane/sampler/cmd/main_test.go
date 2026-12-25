package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"testing"

	"github.com/agentydragon/ducktape/agentplane/net/peertls/peertlsconfig"
	samplersettings "github.com/agentydragon/ducktape/agentplane/sampler/internal/settings"
	"github.com/agentydragon/ducktape/agentplane/sampler/samplerconfig"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/durationpb"
)

func TestStartupDiagnosticsReportFieldAndOmitRawError(t *testing.T) {
	var output bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&output, nil))
	config := validStartupDiagnosticConfig(t)
	config.TurnTimeout = durationpb.New(0)
	_, err := samplersettings.New(config)
	logger.Error("central sampler stopped", startupLogAttrs(atStartupStage("validate_settings", err))...)
	line := output.String()
	for _, want := range []string{"validate_settings", "turn_timeout"} {
		if !strings.Contains(line, want) {
			t.Fatalf("diagnostic log lacks %q: %s", want, line)
		}
	}

	output.Reset()
	secret := "credential-sentinel"
	config = validStartupDiagnosticConfig(t)
	connection := config.Connections["provider"]
	connection.Tls = &peertlsconfig.ClientTLS{CaFile: proto.String("relative-path"), ServerUri: proto.String("spiffe://secret.invalid/service")}
	connection.Auth.GetBearer().Source = &samplerconfig.BearerAuth_Credential{Credential: secret}
	config.Connections = map[string]*samplerconfig.Connection{"connection-sentinel": connection}
	model := config.Models["route"]
	model.Connection = proto.String("connection-sentinel")
	config.Models = map[string]*samplerconfig.Model{"model-sentinel": model}
	_, validationErr := samplersettings.New(config)
	if validationErr == nil {
		t.Fatal("accepted invalid provider TLS settings")
	}
	wrappedTLS := fmt.Errorf("credential=%s: %w", secret, validationErr)
	logger.Error("central sampler stopped", startupLogAttrs(atStartupStage("validate_settings", wrappedTLS))...)
	line = output.String()
	for _, hidden := range []string{secret, "model-sentinel", "connection-sentinel", "relative-path", "secret.invalid"} {
		if strings.Contains(line, hidden) {
			t.Fatalf("startup log disclosed wrapped TLS error detail %q: %s", hidden, line)
		}
	}
	if !strings.Contains(line, "validate_settings") || !strings.Contains(line, "connections.tls") {
		t.Fatalf("diagnostic log lacks stage: %s", line)
	}

	output.Reset()
	dsn := "postgresql://sampler:db-password@db.internal/sampler"
	logger.Error("central sampler stopped", startupLogAttrs(atStartupStage("database_migrations", errors.New(dsn)))...)
	line = output.String()
	if strings.Contains(line, dsn) || strings.Contains(line, "db-password") || strings.Contains(line, "db.internal") {
		t.Fatalf("startup log disclosed raw database error: %s", line)
	}
	if !strings.Contains(line, "database_migrations") {
		t.Fatalf("diagnostic log lacks stage: %s", line)
	}
}

func validStartupDiagnosticConfig(t *testing.T) *samplerconfig.Settings {
	t.Helper()
	config := &samplerconfig.Settings{}
	if err := protojson.Unmarshal([]byte(`{
		"environment_namespace": "fixture",
		"models": {"route": {"connection": "provider", "provider_model": "model", "api": "responses", "responses": {"api_dialect": "RESPONSES_DIALECT_LITE"}, "exec_tool_encoding": "EXEC_ENCODING_FREEFORM", "reasoning_efforts": ["high"]}},
		"connections": {"provider": {"base_url": "https://provider.invalid", "auth": {"bearer": {"credential": "fixture-secret"}}}},
		"rpc": {"listen_address": "127.0.0.1:8083", "tls": {"cert_file": "/fixture/tls.crt", "key_file": "/fixture/tls.key"}, "spiffe": {"ca_file": "/fixture/ca.pem"}},
		"code_mode_host": "/usr/local/bin/codex-code-mode-host",
		"executor_codex": "/usr/local/bin/codex",
		"logs": "/tmp/sampler-logs",
		"gateway": {"target": "runtime-gateway.fixture.svc:8082", "tls": {"ca_file": "/fixture/ca.pem", "server_uri": "spiffe://agentplane/runtime-proxy", "cert_file": "/fixture/svid/tls.crt", "key_file": "/fixture/svid/tls.key", "client_uri": "spiffe://agentplane/central-sampler"}},
		"max_live_sessions": 1,
		"journal_code_mode_frames": false,
		"background_migrations": {"lease": "60s", "lock_timeout": "1s", "batch_delay": "0s", "pass_delay": "0s", "poll": "1s", "max_retained_wal_bytes": "1073741824", "status_interval": "1s"},
		"rpc_timeout": "1s",
		"lease": "60s"
	}`), config); err != nil {
		t.Fatal(err)
	}
	if _, err := samplersettings.New(config); err != nil {
		t.Fatalf("diagnostic settings fixture is invalid: %v", err)
	}
	return config
}

func TestStartupFailurePreservesCancellation(t *testing.T) {
	if !errors.Is(atStartupStage("service_runtime", context.Canceled), context.Canceled) {
		t.Fatal("startup stage wrapper hid cancellation")
	}
}

func TestOwnershipCommandParsesMaintenanceModesBeforeOpeningDatabase(t *testing.T) {
	t.Setenv(samplersettings.DatabaseURLEnv, "")
	tests := []struct {
		args []string
		want string
	}{
		{args: []string{"ownership", "unknown"}, want: `unknown ownership mode "unknown"`},
		{args: []string{"ownership", "inventory"}, want: "--account-uid is required"},
		{args: []string{"ownership", "forward", "--account-uid", "account-a"}, want: "--manifest is required for forward and reverse"},
		{args: []string{"ownership", "inventory", "--account-uid", "account-a", "--manifest", "/ids.json"}, want: "inventory does not accept --manifest"},
	}
	for _, test := range tests {
		t.Run(strings.Join(test.args, " "), func(t *testing.T) {
			var output bytes.Buffer
			handled, err := runOwnershipCommand(context.Background(), test.args, &output)
			if !handled {
				t.Fatal("maintenance command was not handled")
			}
			if err == nil || err.Error() != test.want {
				t.Fatalf("runOwnershipCommand error = %v, want %q", err, test.want)
			}
			if output.Len() != 0 {
				t.Fatalf("invalid maintenance command wrote stdout: %q", output.String())
			}
		})
	}
}

func TestCompactJournalRequiresScopeAndMode(t *testing.T) {
	t.Setenv(samplersettings.DatabaseURLEnv, "")
	for _, args := range [][]string{
		{},
		{"--all"},
		{"--apply"},
		{"--all", "--session", "one", "--dry-run"},
		{"--session", "one", "--apply", "--dry-run"},
		{"--all", "--apply", "extra"},
	} {
		if err := runCompactJournal(t.Context(), args); err == nil || !strings.Contains(err.Error(), "select exactly one") {
			t.Errorf("compact-journal %v: got %v, want scope/mode error", args, err)
		}
	}
	for _, args := range [][]string{{"--session", "one", "--dry-run"}, {"--all", "--apply"}} {
		if err := runCompactJournal(t.Context(), args); err == nil || !strings.Contains(err.Error(), samplersettings.DatabaseURLEnv) {
			t.Errorf("compact-journal %v: got %v, want missing database URL", args, err)
		}
	}
	if err := runCompactJournal(t.Context(), []string{
		"--session", "one", "--dry-run", "--event-block-level=5",
	}); err == nil || !strings.Contains(err.Error(), "invalid event block profile") {
		t.Fatalf("invalid compact-journal profile error=%v", err)
	}
}

func TestCompactJournalRejectsExplicitInvalidLimitsBeforeConnecting(t *testing.T) {
	t.Setenv(samplersettings.DatabaseURLEnv, "")
	for _, args := range [][]string{
		{"--max-blocks-per-txn=0"},
		{"--lock-wait=0", "--lock-hold=0"},
		{"--busy-retries=-1"},
		{"--batch-delay=-1s"},
		{"--retry-delay=-1s"},
	} {
		err := runCompactJournal(t.Context(), append([]string{"--all", "--dry-run"}, args...))
		if err == nil || strings.Contains(err.Error(), samplersettings.DatabaseURLEnv) {
			t.Errorf("compact-journal %v: expected invalid limits before database access, got %v", args, err)
		}
	}
}

func TestVerifyJournalRejectsArgumentsAndRequiresDatabaseURL(t *testing.T) {
	t.Setenv(samplersettings.DatabaseURLEnv, "")
	if err := runVerifyJournal(t.Context(), []string{"--all"}); err == nil || err.Error() != "verify-journal does not accept arguments" {
		t.Fatalf("verify-journal argument error=%v", err)
	}
	if err := runVerifyJournal(t.Context(), nil); err == nil || !strings.Contains(err.Error(), samplersettings.DatabaseURLEnv) {
		t.Fatalf("verify-journal missing database error=%v", err)
	}
}

func TestJournalDatabaseErrorOmitsConnectionString(t *testing.T) {
	t.Setenv(samplersettings.DatabaseURLEnv, "postgresql+asyncpg://user:secret@localhost/%zz")
	err := runVerifyJournal(t.Context(), nil)
	if err == nil || !strings.Contains(err.Error(), "open sampler database") || strings.Contains(err.Error(), "secret") {
		t.Fatalf("expected a redacted database connection error, got %v", err)
	}
}
