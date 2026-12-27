// Package tunnelconn serves an HTTP server over one hijacked CONNECT tunnel.
package tunnelconn

import (
	"bufio"
	"net"
	"sync"
)

// Buffered serves bytes the CONNECT parser already read ahead before the live connection.
type Buffered struct {
	net.Conn
	Reader *bufio.Reader
}

func (c *Buffered) Read(p []byte) (int, error) { return c.Reader.Read(p) }

// CloseNotify reports Close so a Listener can end the server serving it.
type CloseNotify struct {
	net.Conn
	closed chan struct{}
	once   sync.Once
}

func NewCloseNotify(conn net.Conn) *CloseNotify {
	return &CloseNotify{Conn: conn, closed: make(chan struct{})}
}

func (c *CloseNotify) Close() error {
	c.once.Do(func() { close(c.closed) })
	return c.Conn.Close()
}

// Closed is closed once the connection is, including by a handler that hijacked it.
func (c *CloseNotify) Closed() <-chan struct{} { return c.closed }

// Listener accepts one connection, then blocks until that connection closes or the listener
// does, so the http.Server serving it ends with the connection.
type Listener struct {
	conn   net.Conn
	closed <-chan struct{}
	once   sync.Once

	done      chan struct{}
	closeOnce sync.Once
}

func NewListener(conn net.Conn, closed <-chan struct{}) *Listener {
	return &Listener{conn: conn, closed: closed, done: make(chan struct{})}
}

func (l *Listener) Accept() (net.Conn, error) {
	var conn net.Conn
	l.once.Do(func() { conn = l.conn })
	if conn != nil {
		return conn, nil
	}
	select {
	case <-l.closed:
	case <-l.done:
	}
	return nil, net.ErrClosed
}

func (l *Listener) Close() error {
	l.closeOnce.Do(func() { close(l.done) })
	return nil
}

func (l *Listener) Addr() net.Addr { return l.conn.LocalAddr() }
