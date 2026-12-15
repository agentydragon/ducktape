package vsock

import (
	"context"
	"fmt"
	"io"
	"net"
	"strconv"
	"strings"
	"time"
)

const maxHandshakeBytes = 128

// Dial opens the Firecracker vsock proxy socket and requests the guest port.
// The context controls both connection setup and the CONNECT handshake.
func Dial(ctx context.Context, socketPath string, port uint32) (net.Conn, error) {
	connection, err := (&net.Dialer{}).DialContext(ctx, "unix", socketPath)
	if err != nil {
		return nil, fmt.Errorf("connect to Firecracker vsock proxy %q: %w", socketPath, err)
	}
	stopClose := context.AfterFunc(ctx, func() { _ = connection.Close() })
	keepOpen := false
	defer func() {
		stopClose()
		if !keepOpen {
			_ = connection.Close()
		}
	}()

	if deadline, ok := ctx.Deadline(); ok {
		if err := connection.SetDeadline(deadline); err != nil {
			return nil, fmt.Errorf("set Firecracker vsock handshake deadline: %w", err)
		}
	}
	if _, err := fmt.Fprintf(connection, "CONNECT %d\n", port); err != nil {
		return nil, fmt.Errorf("request Firecracker vsock port %d: %w", port, err)
	}

	// Read only through the newline. The next byte belongs to the guest stream.
	var response [maxHandshakeBytes]byte
	for i := range response {
		if _, err := io.ReadFull(connection, response[i:i+1]); err != nil {
			return nil, fmt.Errorf("read Firecracker vsock handshake: %w", err)
		}
		if response[i] != '\n' {
			continue
		}
		line := string(response[:i])
		portText, ok := strings.CutPrefix(line, "OK ")
		if _, err := strconv.ParseUint(portText, 10, 32); !ok || err != nil {
			return nil, fmt.Errorf("Firecracker vsock rejected port %d: %q", port, strings.TrimSpace(line))
		}
		if err := connection.SetDeadline(time.Time{}); err != nil {
			return nil, fmt.Errorf("clear Firecracker vsock handshake deadline: %w", err)
		}
		if err := ctx.Err(); err != nil {
			return nil, fmt.Errorf("Firecracker vsock handshake canceled: %w", err)
		}
		if !stopClose() {
			return nil, fmt.Errorf("Firecracker vsock handshake canceled: %w", ctx.Err())
		}
		keepOpen = true
		return connection, nil
	}
	return nil, fmt.Errorf("Firecracker vsock handshake exceeded %d bytes", maxHandshakeBytes)
}
