package serving

import (
	"maps"

	"github.com/agentydragon/ducktape/agentplane/environments/runtimeproxy"
)

// AddFixtureGateway shares one address in host-process tests. This extension is
// built only into the test binary, before the listener starts accepting calls.
func (s *Server) AddFixtureGateway(sessions, executors []string) error {
	proxy := s.settings.GetRuntimeProxy()
	methods, err := (runtimeproxy.Config{
		RuntimeReaders: proxy.GetReaders(), ControllerServices: proxy.GetControllerCallers(),
		SessionServices: sessions, ExecutorServices: executors,
	}).Methods()
	if err != nil {
		return err
	}
	maps.Copy(s.methods, methods)
	s.proxy.server.RegisterGateway(s.server)
	return nil
}
