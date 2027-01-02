package rpc

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"strings"
	"unicode/utf8"

	pb "github.com/agentydragon/ducktape/agentplane/docs/api/docspb"
	"github.com/agentydragon/ducktape/agentplane/grpc/discovery"
	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	"github.com/agentydragon/ducktape/agentplane/identity/auth/delegationconfig"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

const index = "/index.md"

type Service struct {
	pb.UnimplementedDocsServiceServer
	Root     *os.Root
	MaxBytes int64
}

func Methods(subjects auth.SubjectResolver, identities auth.IdentityUIDReader, delegation *delegationconfig.ServiceDelegation) (auth.Methods, error) {
	// The MCP get_guide handler reads the same public corpus for any admitted
	// connection. Catalog tooling uses the separate configured delegation path.
	read, err := auth.AnySubject(subjects).AllowServiceCallers([]string{peertls.MCPEdgeURI})
	if err != nil {
		return nil, err
	}
	reflect, err := auth.AnySubject(subjects).AllowServiceCallers(auth.ReflectionCallers(delegation, peertls.ActionsURI))
	if err != nil {
		return nil, err
	}
	methods := auth.HealthMethods()
	methods[pb.DocsService_GetGuide_FullMethodName] = read
	methods[discovery.Method] = reflect
	if delegation != nil {
		return methods.WithConfiguredDelegation(delegation, identities, &pb.DocsService_ServiceDesc)
	}
	return methods, nil
}

func (s *Service) GetGuide(ctx context.Context, req *pb.GetGuideRequest) (*pb.GetGuideResponse, error) {
	path := req.GetPath()
	if path == "" {
		path = index
	}
	if err := ctx.Err(); err != nil {
		return nil, status.FromContextError(err).Err()
	}
	page, err := s.read(strings.TrimPrefix(path, "/"))
	if err := ctx.Err(); err != nil {
		return nil, status.FromContextError(err).Err()
	}
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return nil, status.Error(codes.NotFound, "guide not found; omit path for the index")
	case err != nil:
		slog.ErrorContext(ctx, "could not read published guide", "path", path, "error", err)
		return nil, status.Error(codes.Internal, "could not read published guide")
	}
	return &pb.GetGuideResponse{Path: path, Markdown: page}, nil
}

func (s *Service) read(name string) (string, error) {
	file, err := s.Root.Open(name)
	if err != nil {
		return "", err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() {
		return "", fs.ErrNotExist
	}
	data, err := io.ReadAll(io.LimitReader(file, s.MaxBytes+1))
	if err != nil {
		return "", err
	}
	if int64(len(data)) > s.MaxBytes {
		return "", errors.New("guide exceeds configured byte limit")
	}
	if !utf8.Valid(data) {
		return "", errors.New("guide is not UTF-8")
	}
	return string(data), nil
}
