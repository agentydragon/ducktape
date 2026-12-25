package relay

import (
	"errors"
	"log/slog"
	"os"

	"github.com/agentydragon/ducktape/agentplane/protosettings"
	"google.golang.org/protobuf/proto"
)

func (s *sidecar) current() *routing {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.routing
}

// Stat the configured path, not the old file descriptor: kubelet replaces
// the ..data symlink when publishing a new ConfigMap projection.
func (s *sidecar) pollConfig(applied os.FileInfo) os.FileInfo {
	info, err := os.Stat(s.settingsPath)
	if err == nil {
		if applied != nil && os.SameFile(applied, info) && info.ModTime() == applied.ModTime() && info.Size() == applied.Size() {
			return applied
		}
		err = s.reload()
	}
	if err != nil {
		slog.Warn("keeping previous egress settings", "error", err)
		return nil
	}
	return info
}

// Only the serve loop writes routing. Build every transport before publishing
// the new snapshot, so a rejected update cannot change any live route.
func (s *sidecar) reload() error {
	c, err := loadConfig(s.settingsPath)
	if err != nil {
		return protosettings.Redact("egress sidecar", err)
	}
	old := s.current()
	prev := old.config
	if proto.Equal(prev, c) {
		return nil
	}
	if c.GetListenAddress() != prev.GetListenAddress() || c.GetReadinessListenAddress() != prev.GetReadinessListenAddress() ||
		c.GetPostgresListenAddress() != prev.GetPostgresListenAddress() ||
		!proto.Equal(c.GetReadHeaderTimeout(), prev.GetReadHeaderTimeout()) ||
		!proto.Equal(c.GetIdleTimeout(), prev.GetIdleTimeout()) ||
		c.GetPlatformRoutes().GetListenAddress() != prev.GetPlatformRoutes().GetListenAddress() ||
		(old.platform == nil && len(c.GetPlatformRoutes().GetRoutes()) > 0) {
		return errors.New("listener or HTTP server timeout change requires restart")
	}
	next, err := newRouting(c, old.connections)
	if err != nil {
		return protosettings.Redact("egress sidecar", err)
	}
	next.workloadContext = old.workloadContext
	if err := next.prepareWorkloadRoutes(); err != nil {
		return err
	}
	if old.platform != nil {
		next.platform, err = next.buildPlatform(c.GetPlatformRoutes(), platformKeepalive())
		if err != nil {
			next.closeWorkloadRoutes()
			return err
		}
	}
	next.handler = next.proxyHandler()
	s.mu.Lock()
	s.routing = next
	s.mu.Unlock()
	old.closeWorkloadRoutes()
	old.proxyTransport.CloseIdleConnections()
	if old.platform != nil {
		// RPC admission holds mu while incrementing calls. No new calls can
		// enter this dispatcher after the swap, even on existing HTTP/2 clients.
		go func(d *platformRouteDispatcher) { d.calls.Wait(); d.close() }(old.platform)
	}
	slog.Info("reloaded egress sidecar settings")
	return nil
}
