package environments

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sync"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/client/reference"
	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/rest"
	"kubevirt.io/client-go/kubecli"
)

// ConsoleUnavailableError means Kubernetes refused an attach because this Environment has no
// attachable VM console, for example because it is a Pod Environment or its console is already held.
type ConsoleUnavailableError struct {
	Name   string
	Status int
}

func (e *ConsoleUnavailableError) Error() string {
	return fmt.Sprintf("Environment %s has no attachable VM console: Kubernetes answered %d", e.Name, e.Status)
}

// ConsoleConnector connects through KubeVirt's supported typed client. The typed client applies
// the Kubernetes transport configuration and ServiceAccount credentials to the subresource.
type ConsoleConnector struct{ client kubecli.KubevirtClient }

func NewConsoleConnector(config *rest.Config) (*ConsoleConnector, error) {
	if config == nil {
		return nil, errors.New("Kubernetes REST config is required")
	}
	client, err := kubecli.GetKubevirtClientFromRESTConfig(config)
	if err != nil {
		return nil, fmt.Errorf("configure KubeVirt console client: %w", err)
	}
	return &ConsoleConnector{client: client}, nil
}

// KubeVirt only accepts a name on the console subresource. Read the live
// instance on both sides of the attach, before exposing even buffered bytes.
func (c *ConsoleConnector) instanceUID(ctx context.Context, target *identitypb.EnvironmentTarget) (string, error) {
	vmi, err := c.client.VirtualMachineInstance(target.Namespace).Get(ctx, target.Name, metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		return "", &ConsoleUnavailableError{Name: target.Name, Status: http.StatusNotFound}
	}
	if err != nil {
		return "", fmt.Errorf("read console instance: %w", err)
	}
	if vmi.UID == "" || vmi.DeletionTimestamp != nil || vmi.Labels[reference.EnvironmentUIDLabel] != target.Uid {
		return "", errors.New("console instance does not match the selected Environment")
	}
	return string(vmi.UID), nil
}

// Open returns an output-only console. Canceling ctx interrupts a blocked Read.
// Callers must also close the reader when they stop consuming output.
func (c *ConsoleConnector) Open(ctx context.Context, target *identitypb.EnvironmentTarget) (io.ReadCloser, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	namespace, name := target.GetNamespace(), target.GetName()
	if c == nil || c.client == nil || namespace == "" || name == "" || target.GetUid() == "" {
		return nil, errors.New("KubeVirt console connector, namespace, name and UID are required")
	}
	before, err := c.instanceUID(ctx, target)
	if err != nil {
		return nil, err
	}
	connection, err := c.client.VirtualMachineInstance(namespace).SerialConsole(name, nil)
	if err != nil {
		var statusError interface{ GetStatusCode() int }
		if errors.As(err, &statusError) && statusError.GetStatusCode() != 0 {
			return nil, &ConsoleUnavailableError{Name: name, Status: statusError.GetStatusCode()}
		}
		return nil, err
	}
	if connection == nil {
		return nil, errors.New("KubeVirt console client returned an empty stream")
	}
	// AsConn reads the same binary frames as Stream and releases the KubeVirt
	// round trip on Close. There is no console input to pump.
	conn := connection.AsConn()
	if err := ctx.Err(); err != nil {
		_ = conn.Close()
		return nil, err
	}
	after, err := c.instanceUID(ctx, target)
	if err != nil || before != after {
		_ = conn.Close()
		if err != nil {
			return nil, err
		}
		return nil, errors.New("console instance changed during attach")
	}
	closeConn := sync.OnceValue(conn.Close)
	stop := context.AfterFunc(ctx, func() { _ = closeConn() })
	return &consoleReader{Reader: conn, closeStream: func() error {
		stop()
		return closeConn()
	}}, nil
}

type consoleReader struct {
	io.Reader
	closeStream func() error
}

func (r *consoleReader) Close() error { return r.closeStream() }
