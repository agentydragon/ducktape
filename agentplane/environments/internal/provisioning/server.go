// Package provisioning serves a read-only comparison stream. It is deliberately
// not registered on deployed listeners during protocol development.
package provisioning

import (
	"context"
	"time"

	"github.com/agentydragon/ducktape/agentplane/environments/internal/recordstore"
	pb "github.com/agentydragon/ducktape/agentplane/environments/provisioning/v1"
	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// Server serves one existing controller namespace to one direct service peer.
type Server struct {
	pb.UnimplementedProvisioningServiceServer
	Records       *recordstore.Store
	VolumeRefresh time.Duration
	Namespace     string
	Caller        string
}

func (s *Server) authorize(ctx context.Context) error {
	admitted, err := auth.Admitted(ctx)
	if err != nil {
		return err
	}
	if peer, ok := admitted.(auth.ServiceAdmission); !ok || s.Caller == "" || peer.Caller.SPIFFEID != s.Caller {
		return status.Error(codes.PermissionDenied, "provisioner required")
	}
	return nil
}
