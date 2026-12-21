package sessions

import (
	apppb "github.com/agentydragon/ducktape/agentplane/app/appservicepb"
	"github.com/agentydragon/ducktape/agentplane/app/internal/httpapi"
)

// RegisterRoutes mounts Session creation through the registrar's authenticated boundary.
func (h *Handler) RegisterRoutes(server httpapi.RouteRegistrar) error {
	httpapi.RegisterUnary(server, apppb.AppService_CreateSession_FullMethodName, h.CreateSession, false)
	return nil
}
