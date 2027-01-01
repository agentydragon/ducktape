package grpcmethods

import (
	"context"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	peertlstesting "github.com/agentydragon/ducktape/agentplane/net/peertls/testing"
	"github.com/agentydragon/ducktape/agentplane/testing/grpcserver"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"
)

type callerKey struct{}

// Caller selects a fixture connection locally. Authorization metadata reaches the server unchanged.
func Caller(ctx context.Context, name string) context.Context {
	return context.WithValue(ctx, callerKey{}, name)
}

// Connections routes generated clients to real connections by Caller. The empty name
// selects TLS without a client certificate. Populate the map before making calls.
type Connections map[string]*grpc.ClientConn

func (c Connections) lookup(name string) *grpc.ClientConn {
	if conn := c[name]; conn != nil {
		return conn
	}
	// A fixture mistake must never pass a test expecting an authentication error.
	panic("unknown fixture caller: " + name)
}

func (c Connections) Invoke(ctx context.Context, method string, args, reply any, opts ...grpc.CallOption) error {
	name, _ := ctx.Value(callerKey{}).(string)
	return c.lookup(name).Invoke(ctx, method, args, reply, opts...)
}

func (c Connections) NewStream(ctx context.Context, desc *grpc.StreamDesc, method string, opts ...grpc.CallOption) (grpc.ClientStream, error) {
	name, _ := ctx.Value(callerKey{}).(string)
	return c.lookup(name).NewStream(ctx, desc, method, opts...)
}

// TLSServer exposes its address and issuer for tests that need additional clients after startup.
type TLSServer struct {
	Connections
	Address string
	CA      *peertlstesting.CA
}

// AsCaller selects a fixed connection even when the call context names another caller.
func AsCaller(server *TLSServer, uri string) *grpc.ClientConn {
	return server.lookup(uri)
}

// Anonymous connects without presenting a client certificate, pinning the server identity.
func Anonymous(t *testing.T, address, caFile, serverURI string) *grpc.ClientConn {
	t.Helper()
	security, err := (&peertls.ClientTLS{CAFile: caFile, ServerURI: serverURI}).Credentials()
	if err != nil {
		t.Fatal(err)
	}
	return grpcserver.NewClient(t, address, grpc.WithNoProxy(), grpc.WithTransportCredentials(security))
}

// ServeTLS exercises method policies over real TLS with separately issued client identities.
// Requests without a Caller selector use server-authenticated TLS without a client leaf.
func ServeTLS(t *testing.T, serverURI string, methods auth.Methods, register func(*grpc.Server), callers ...string) *TLSServer {
	t.Helper()
	return ServeTLSWithTimeout(t, 5*time.Second, serverURI, methods, register, callers...)
}

// ServeTLSWithTimeout serves with the given method-admission timeout, including zero.
func ServeTLSWithTimeout(t *testing.T, admissionTimeout time.Duration, serverURI string, methods auth.Methods, register func(*grpc.Server), callers ...string) *TLSServer {
	t.Helper()
	return ServeTLSWithOptions(t, admissionTimeout, serverURI, methods, nil, register, callers...)
}

// ServeTLSWithOptions appends server options after method admission and TLS setup.
func ServeTLSWithOptions(t *testing.T, admissionTimeout time.Duration, serverURI string, methods auth.Methods, options []grpc.ServerOption, register func(*grpc.Server), callers ...string) *TLSServer {
	t.Helper()
	ca := peertlstesting.NewCA(t)
	serving := ca.Issue(t, serverURI)
	serverTLS, err := serving.WorkloadServerTLSConfigWithServices(serverURI, true)
	if err != nil {
		t.Fatal(err)
	}
	serverOptions := append(methods.ServerOptions(admissionTimeout), grpc.Creds(credentials.NewTLS(serverTLS)))
	server := grpc.NewServer(append(serverOptions, options...)...)
	register(server)
	address := grpcserver.Serve(t, server)
	connections := Connections{"": Anonymous(t, address, ca.RootFile, serverURI)}
	for _, uri := range callers {
		if connections[uri] == nil {
			connections[uri] = ca.Connect(t, address, uri, serverURI, grpc.WithNoProxy())
		}
	}
	return &TLSServer{Connections: connections, Address: address, CA: ca}
}
