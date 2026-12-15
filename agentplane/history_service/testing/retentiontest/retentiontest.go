// Package retentiontest serves protected History journal fixtures.
package retentiontest

import (
	"database/sql"
	"testing"
	"time"

	ingresspb "github.com/agentydragon/ducktape/agentplane/history_service/api/ingress/session_ingresspb"
	"github.com/agentydragon/ducktape/agentplane/history_service/internal/ingress"
	"github.com/agentydragon/ducktape/agentplane/history_service/internal/storage"
	historytesting "github.com/agentydragon/ducktape/agentplane/history_service/testing"
	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	peertlstesting "github.com/agentydragon/ducktape/agentplane/net/peertls/testing"
	eventlogpb "github.com/agentydragon/ducktape/agentplane/proto/event_log"
	"github.com/agentydragon/ducktape/agentplane/testing/grpcserver"
	"github.com/google/uuid"
	"google.golang.org/grpc"
)

// StartSamplerRetention serves the real retention RPC over service mTLS and
// seeds the original entries in History's PostgreSQL tables.
func StartSamplerRetention(t *testing.T, db *sql.DB, ca *peertlstesting.CA, binding *ingresspb.SamplerJournalBinding, entries []*eventlogpb.EventEntry) string {
	t.Helper()
	ctx := t.Context()
	if err := historytesting.SetupIntegrationDatabase(ctx, db); err != nil {
		t.Fatal(err)
	}
	store := storage.NewStore(db, storage.Options{SamplerServiceActor: peertls.CentralSamplerURI})
	id := uuid.MustParse(binding.GetSessionId())
	writer := storage.ServiceWriter{SPIFFEID: peertls.CentralSamplerURI}
	executor := binding.GetExecutor()
	sandbox := storage.Sandbox{Namespace: executor.GetNamespace(), Name: executor.GetName(), UID: executor.GetUid()}
	execution := binding.GetExecutionIdentity()
	identity := storage.Identity{Name: execution.GetName(), UID: execution.GetUid()}
	if _, err := store.BindServiceWriter(ctx, id, writer, sandbox, &identity); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Append(ctx, id, entries); err != nil {
		t.Fatal(err)
	}
	rule, err := auth.Services([]string{peertls.CentralSamplerURI})
	if err != nil {
		t.Fatal(err)
	}
	methods := auth.Methods{
		ingresspb.SamplerJournalRetention_GetProtection_FullMethodName:        rule,
		ingresspb.SamplerJournalRetention_ProtectPrefix_FullMethodName:        rule,
		ingresspb.SamplerJournalRetention_ReadProtectedJournal_FullMethodName: rule,
	}
	creds, err := ca.Issue(t, peertls.HistoryIngressURI).ServerCredentials(peertls.CentralSamplerURI)
	if err != nil {
		t.Fatal(err)
	}
	server := grpc.NewServer(append(methods.ServerOptions(10*time.Second), grpc.Creds(creds))...)
	ingresspb.RegisterSamplerJournalRetentionServer(server, &ingress.SamplerJournalRetention{History: store, RequestTimeout: 10 * time.Second, AllowProtect: true})
	return grpcserver.Serve(t, server)
}
