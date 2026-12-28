package server

import (
	"net/http"

	"github.com/agentydragon/ducktape/agentplane/action_service/api/linkage_servicepb"
	apphttp "github.com/agentydragon/ducktape/agentplane/app/internal/httpapi"
	drafthttp "github.com/agentydragon/ducktape/agentplane/app/internal/httpapi/drafts"
	metadatahttp "github.com/agentydragon/ducktape/agentplane/app/internal/httpapi/metadata"
	operatorhttp "github.com/agentydragon/ducktape/agentplane/app/internal/httpapi/operator"
	sessionhttp "github.com/agentydragon/ducktape/agentplane/app/internal/httpapi/sessions"
	streamhttp "github.com/agentydragon/ducktape/agentplane/app/internal/httpapi/streams"
)

// routeOwners are the resource handlers composed by Run at the authenticated HTTP boundary.
type routeOwners struct {
	drafts          *drafthttp.Handler
	appConfig       *apphttp.AppConfigHandler
	sessions        *sessionhttp.Handler
	metadata        *metadatahttp.Handler
	operatorLinkage linkage_servicepb.LinkageServiceClient
	systemStatus    *apphttp.SystemStatusHandler
	streams         streamhttp.Dependencies
	traceRelay      http.Handler
}

func registerRoutes(server *httpServer, owners routeOwners) {
	owners.appConfig.RegisterRoutes(server)
	owners.sessions.RegisterRoutes(server)
	owners.metadata.RegisterRoutes(server)
	owners.drafts.RegisterRoutes(server)
	operatorhttp.RegisterRoutes(server.mux, owners.operatorLinkage)
	owners.systemStatus.RegisterRoutes(server)
	server.RegisterRawRoute("POST /telemetry/v1/traces", owners.traceRelay, true)
	streamhttp.RegisterRoutes(server, server.DrainDone(), owners.streams)
}
