package runtimecontrol

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strconv"
	"time"

	environmentruntimepb "github.com/agentydragon/ducktape/agentplane/env/runtime/control/environmentruntimepb"
	"github.com/agentydragon/ducktape/agentplane/grpc/rpcerrors"
	"github.com/agentydragon/ducktape/agentplane/grpc/streaming"
	"github.com/agentydragon/ducktape/agentplane/identity/credentials/workloadid"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	"github.com/agentydragon/ducktape/agentplane/observability"
	sandboxapi "github.com/agentydragon/ducktape/agentplane/sandboxes/api"
	"google.golang.org/grpc"
	corev1 "k8s.io/api/core/v1"
)

const runtimeWatchHeartbeatTimeout = 30 * time.Second

// RuntimeWatcher observes an Environment Runtime's facts directly. It is passive: reconnect and
// incarnation-generation decisions belong to its caller.
type RuntimeWatcher struct {
	Security peertls.Security
}

// Watch follows one current Pod incarnation until the stream ends, becomes unhealthy,
// or its context is cancelled. The Controller binds the Runtime incarnation without
// owning Gateway admission or executor lifetimes.
func (w RuntimeWatcher) Watch(
	ctx context.Context,
	sandbox *sandboxapi.Sandbox,
	pod *corev1.Pod,
	credentialID string,
	receive func(*environmentruntimepb.WatchStateResponse) error,
) error {
	if sandbox == nil || pod == nil {
		return errors.New("Sandbox and Environment Runtime Pod are required")
	}
	if receive == nil {
		return errors.New("state response receiver is required")
	}
	if sandbox.UID == "" || pod.UID == "" || pod.Status.PodIP == "" {
		return errors.New("Sandbox UID, Environment Runtime Pod UID, and Pod IP are required")
	}
	peerURI, err := (workloadid.ID{
		Namespace: sandbox.Namespace, Name: sandbox.Name, CredentialID: credentialID,
	}).URI()
	if err != nil {
		return fmt.Errorf("derive Environment Runtime peer identity: %w", err)
	}
	credentials, err := w.Security.ClientCredentials(peerURI)
	if err != nil {
		return fmt.Errorf("configure Environment Runtime transport: %w", err)
	}
	target := net.JoinHostPort(pod.Status.PodIP, strconv.Itoa(sandboxapi.EnvironmentRuntimeServicePort))
	conn, err := grpc.NewClient(
		target,
		grpc.WithTransportCredentials(credentials),
		grpc.WithNoProxy(),
		grpc.WithDisableRetry(),
		observability.GRPCClientOption(), rpcerrors.UnaryOption(), rpcerrors.StreamOption(),
	)
	if err != nil {
		return fmt.Errorf("create Environment Runtime connection: %w", err)
	}
	defer conn.Close()

	watchCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	watch, err := environmentruntimepb.NewEnvironmentRuntimeClient(conn).WatchState(watchCtx, &environmentruntimepb.WatchStateRequest{
		SandboxUid: string(sandbox.UID), IncarnationUid: string(pod.UID), ObserveOnly: true,
	})
	if err != nil {
		return fmt.Errorf("start observe-only Runtime state watch: %w", err)
	}

	return streaming.ReceiveWithHeartbeat(watchCtx, runtimeWatchHeartbeatTimeout,
		errors.New("Environment Runtime state heartbeat timed out"), watch.Recv,
		func(err error) error {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return err
		},
		func(response *environmentruntimepb.WatchStateResponse) error {
			if err := w.Security.AuthorizePeer(watch.Context(), peerURI); err != nil {
				return fmt.Errorf("authenticate Runtime peer: %w", err)
			}
			if response == nil || response.GetSandboxUid() != string(sandbox.UID) ||
				response.GetIncarnationUid() != string(pod.UID) || response.GetFacts() == nil {
				return errors.New("Environment Runtime state has invalid identity or facts")
			}
			return receive(response)
		})
}
