// Package httpconnect opens HTTP CONNECT tunnels over existing connections.
package httpconnect

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"net/url"
	"time"
)

// Limits bounds the CONNECT exchange and the refusal body Open reads into memory.
type Limits struct {
	HandshakeTimeout    time.Duration
	MaxRefusalBodyBytes int64
}

// RefusedError is a CONNECT the proxy answered with other than 200. Response's body has been read
// into memory, so it outlives the closed connection.
type RefusedError struct {
	Authority string
	Response  *http.Response
}

func (e *RefusedError) Error() string {
	return fmt.Sprintf("CONNECT to %q refused: %s", e.Authority, e.Response.Status)
}

// Open sends a CONNECT request over connection and returns the established
// tunnel. The caller supplies the already-dialed connection and the only
// request headers to send. Calling Open transfers ownership of connection:
// Open closes it on every error, and the caller owns the returned connection
// on success. A refusal is a *RefusedError.
func Open(ctx context.Context, connection net.Conn, authority string, headers http.Header, limits Limits) (net.Conn, error) {
	keep := false
	defer func() {
		if !keep {
			_ = connection.Close()
		}
	}()

	if limits.HandshakeTimeout <= 0 || limits.MaxRefusalBodyBytes <= 0 || limits.MaxRefusalBodyBytes == math.MaxInt64 {
		return nil, fmt.Errorf("invalid CONNECT limits: %+v", limits)
	}
	handshakeCtx, cancel := context.WithTimeout(ctx, limits.HandshakeTimeout)
	defer cancel()
	deadline, _ := handshakeCtx.Deadline()
	if err := connection.SetDeadline(deadline); err != nil {
		return nil, fmt.Errorf("set CONNECT handshake deadline: %w", err)
	}

	interrupted := make(chan struct{})
	stopInterrupt := context.AfterFunc(handshakeCtx, func() {
		_ = connection.Close()
		close(interrupted)
	})
	defer func() {
		if !keep {
			if !stopInterrupt() {
				<-interrupted
			}
		}
	}()

	request := &http.Request{
		Method: http.MethodConnect,
		URL:    &url.URL{Host: authority},
		Host:   authority,
		Header: headers.Clone(),
	}
	if err := request.WriteProxy(connection); err != nil {
		return nil, handshakeError(handshakeCtx, authority, "write request", err)
	}
	reader := bufio.NewReader(connection)
	response, err := http.ReadResponse(reader, request)
	if err != nil {
		return nil, handshakeError(handshakeCtx, authority, "read response", err)
	}
	if response.StatusCode != http.StatusOK {
		// The connection closes on refusal. Closing the original response body here would drain it.
		body, err := io.ReadAll(io.LimitReader(response.Body, limits.MaxRefusalBodyBytes+1))
		if err != nil {
			return nil, handshakeError(handshakeCtx, authority, "read refusal body", err)
		}
		if int64(len(body)) > limits.MaxRefusalBodyBytes {
			return nil, fmt.Errorf("CONNECT to %q refused (%s) with a body over %d bytes", authority, response.Status, limits.MaxRefusalBodyBytes)
		}
		response.Body = io.NopCloser(bytes.NewReader(body))
		return nil, &RefusedError{Authority: authority, Response: response}
	}
	if err := handshakeCtx.Err(); err != nil {
		return nil, fmt.Errorf("CONNECT handshake canceled: %w", err)
	}
	if err := connection.SetDeadline(time.Time{}); err != nil {
		return nil, fmt.Errorf("clear CONNECT handshake deadline: %w", err)
	}
	if !stopInterrupt() {
		<-interrupted
		return nil, fmt.Errorf("CONNECT handshake canceled: %w", handshakeCtx.Err())
	}
	keep = true
	return &bufferedConn{Conn: connection, reader: reader}, nil
}

func handshakeError(ctx context.Context, authority, operation string, err error) error {
	if contextErr := ctx.Err(); contextErr != nil {
		return fmt.Errorf("CONNECT handshake canceled: %w", contextErr)
	}
	return fmt.Errorf("%s CONNECT to %q: %w", operation, authority, err)
}

type bufferedConn struct {
	net.Conn
	reader *bufio.Reader
}

func (connection *bufferedConn) Read(p []byte) (int, error) {
	return connection.reader.Read(p)
}
