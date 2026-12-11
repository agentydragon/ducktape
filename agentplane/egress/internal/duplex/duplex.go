// Package duplex copies opaque streams between egress tunnel endpoints.
package duplex

import (
	"context"
	"errors"
	"io"
	"net"
	"sync"
)

type Endpoint struct {
	net.Conn
	Reader io.Reader // Optional reader retaining bytes buffered during setup.
	// CloseAfterWrite closes the whole connection after copying into it.
	// Otherwise, Copy sends a write half-close when supported.
	CloseAfterWrite bool
}

// Copy waits for both directions. Cancellation or a copy error closes both
// connections to unblock the pumps. The caller owns normal cleanup.
func Copy(ctx context.Context, left, right Endpoint) error {
	closeBoth := sync.OnceFunc(func() {
		_ = left.Close()
		_ = right.Close()
	})
	stop := context.AfterFunc(ctx, closeBoth)
	defer stop()
	results := make(chan error, 2)
	pump := func(dst, src Endpoint) {
		reader := src.Reader
		if reader == nil {
			reader = src.Conn
		}
		_, err := io.Copy(dst.Conn, reader)
		if err != nil {
			closeBoth()
		} else if dst.CloseAfterWrite {
			_ = dst.Close()
		} else if writer, ok := dst.Conn.(interface{ CloseWrite() error }); ok {
			_ = writer.CloseWrite()
		}
		results <- err
	}
	go pump(right, left)
	go pump(left, right)
	first, second := <-results, <-results
	if ctx.Err() != nil {
		closeBoth()
		return nil
	}
	for _, err := range []error{first, second} {
		if err != nil && !errors.Is(err, net.ErrClosed) && !errors.Is(err, io.ErrClosedPipe) {
			return err
		}
	}
	return nil
}
