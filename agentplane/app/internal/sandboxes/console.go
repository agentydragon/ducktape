package sandboxes

import (
	"context"
	"errors"
	"fmt"
	"io"
	"sync"

	"k8s.io/client-go/rest"
	"kubevirt.io/client-go/kubecli"
)

// ConsoleUnavailableError means Kubernetes refused an attach because this Sandbox has no
// attachable VM console, for example because it is a Pod Sandbox or its console is already held.
type ConsoleUnavailableError struct {
	Name   string
	Status int
}

func (e *ConsoleUnavailableError) Error() string {
	return fmt.Sprintf("sandbox %s has no attachable VM console: Kubernetes answered %d", e.Name, e.Status)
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

// Open returns an output-only console. Canceling ctx interrupts a blocked Read.
// Callers must also close the reader when they stop consuming output.
func (c *ConsoleConnector) Open(ctx context.Context, namespace, name string) (io.ReadCloser, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if c == nil || c.client == nil || namespace == "" || name == "" {
		return nil, errors.New("KubeVirt console connector, namespace and name are required")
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
