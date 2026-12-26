package historyexport

import (
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	peertlstesting "github.com/agentydragon/ducktape/agentplane/net/peertls/testing"
)

func TestOpenJournalMaintenanceConnRequiresVerifiedSamplerTLS(t *testing.T) {
	if _, err := OpenJournalMaintenanceConn("no-dial", nil, time.Second); err == nil {
		t.Fatal("accepted a plaintext journal-maintenance destination")
	}

	ca := peertlstesting.NewCA(t)
	wrongActor := ca.IssueClientTLS(t, peertls.AppURI, peertls.HistoryIngressURI)
	if _, err := OpenJournalMaintenanceConn("no-dial", wrongActor, time.Second); err == nil {
		t.Fatal("accepted another service actor as central sampler")
	}

	wrongServer := ca.IssueClientTLS(t, peertls.CentralSamplerURI, peertls.ActionsURI)
	if _, err := OpenJournalMaintenanceConn("no-dial", wrongServer, time.Second); err == nil {
		t.Fatal("accepted a non-History TLS server")
	}
}
