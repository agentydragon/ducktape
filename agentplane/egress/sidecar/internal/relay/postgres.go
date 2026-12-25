package relay

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"sync"

	"github.com/agentydragon/ducktape/agentplane/egress/internal/duplex"
)

const postgresAuthority = "postgres.agentplane.invalid:5432"

// servePostgres accepts raw PostgreSQL client streams and gives each connection its own
// authenticated CONNECT to the central proxy. The special authority is never resolved locally.
func (s *sidecar) servePostgres(ctx context.Context, listener net.Listener) error {
	var connections sync.WaitGroup
	defer connections.Wait()
	tracked := &trackingListener{Listener: listener, sidecar: s.current().connections}
	for {
		client, err := tracked.Accept()
		if err != nil {
			if errors.Is(err, net.ErrClosed) {
				return nil
			}
			return err
		}
		connections.Add(1)
		go func() {
			defer connections.Done()
			s.current().handlePostgres(ctx, client)
		}()
	}
}

func (s *routing) handlePostgres(ctx context.Context, client net.Conn) {
	defer func() {
		s.track(client, false)
		_ = client.Close()
	}()

	setupCtx, cancel := s.routeEstablishmentContext(ctx)
	// Send no caller headers or identity; the central proxy authenticates the sidecar's SVID.
	upstream, tunnel, release, err := s.openTrackedTunnel(setupCtx, postgresAuthority, http.Header{"User-Agent": {""}})
	cancel()
	if err != nil {
		slog.Warn("PostgreSQL central proxy CONNECT failed", "authority", postgresAuthority, "error", err)
		return
	}
	defer release()
	if err := duplex.Copy(ctx, duplex.Endpoint{Conn: client}, duplex.Endpoint{Conn: upstream, Reader: tunnel}); err != nil {
		slog.Warn("PostgreSQL relay ended with connection error", "authority", postgresAuthority, "error", err)
	}
}
