package historyexport

import (
	"errors"
	"time"

	"github.com/agentydragon/ducktape/agentplane/grpc/svidclient"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	"google.golang.org/grpc"
)

// OpenJournalMaintenanceConn dials History ingress as the Sampler service.
// Journal maintenance authenticates the service directly even after the
// execution Identity retires.
func OpenJournalMaintenanceConn(target string, tls *peertls.ClientTLS, timeout time.Duration) (*grpc.ClientConn, error) {
	if tls == nil || tls.ServerURI != peertls.HistoryIngressURI {
		return nil, errors.New("journal maintenance requires verified History ingress TLS")
	}
	if err := tls.ValidateCaller(peertls.CentralSamplerURI); err != nil {
		return nil, err
	}
	return svidclient.Dial(target, timeout, tls)
}
