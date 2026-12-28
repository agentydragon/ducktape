// Package database configures bounded connections for the egress service's PostgreSQL database.
package database

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net"
	"net/url"
	"strconv"
	"time"

	"github.com/lib/pq"
)

// Config supplies the pool and both PostgreSQL listeners with the same connection settings.
type Config struct {
	URL              string
	OperationTimeout time.Duration
}

// Open opens the egress database with bounded connects and socket I/O.
func (c Config) Open(applicationName string, maxOpen, maxIdle int) (*sql.DB, error) {
	dsn, err := c.DSN(applicationName)
	if err != nil {
		return nil, err
	}
	connector, err := pq.NewConnector(dsn)
	if err != nil {
		return nil, err
	}
	connector.Dialer(boundedDialer{Dialer: net.Dialer{Timeout: c.OperationTimeout}})
	db := sql.OpenDB(connector)
	db.SetMaxOpenConns(maxOpen)
	db.SetMaxIdleConns(maxIdle)
	return db, nil
}

// lib/pq normally handles a context deadline by sending PostgreSQL a separate cancel
// request. When the network drops packets that cancel cannot reach the server, so also
// bound reads and writes on the original socket. In particular a lost COMMIT reply must
// fail closed and free the connection rather than stall a pool slot indefinitely.
type boundedDialer struct{ net.Dialer }

func (d boundedDialer) Dial(network, address string) (net.Conn, error) {
	return d.DialContext(context.Background(), network, address)
}

func (d boundedDialer) DialTimeout(network, address string, timeout time.Duration) (net.Conn, error) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	return d.DialContext(ctx, network, address)
}

func (d boundedDialer) DialContext(ctx context.Context, network, address string) (net.Conn, error) {
	conn, err := d.Dialer.DialContext(ctx, network, address)
	if err != nil {
		return nil, err
	}
	return boundedConn{Conn: conn, timeout: d.Timeout}, nil
}

type boundedConn struct {
	net.Conn
	timeout time.Duration
}

func (c boundedConn) Read(buf []byte) (int, error) {
	if err := c.SetReadDeadline(time.Now().Add(c.timeout)); err != nil {
		return 0, err
	}
	return c.Conn.Read(buf)
}

func (c boundedConn) Write(buf []byte) (int, error) {
	if err := c.SetWriteDeadline(time.Now().Add(c.timeout)); err != nil {
		return 0, err
	}
	return c.Conn.Write(buf)
}

// DSN adds the connect timeout and application name to a postgres URL unless it sets
// them. The URL is never part of an error: it carries the password.
func (c Config) DSN(applicationName string) (string, error) {
	if c.OperationTimeout <= 0 {
		return "", errors.New("database operation timeout must be positive")
	}
	parsed, err := url.Parse(c.URL)
	if err != nil {
		var urlErr *url.Error
		if errors.As(err, &urlErr) {
			err = urlErr.Err
		}
		return "", fmt.Errorf("invalid database URL: %w", err)
	}
	if parsed.Scheme != "postgres" && parsed.Scheme != "postgresql" {
		return "", fmt.Errorf("database URL must use the postgres or postgresql scheme, not %q", parsed.Scheme)
	}
	// lib/pq takes whole seconds. Round up so subsecond limits never disable the timeout.
	seconds := 1 + (c.OperationTimeout-1)/time.Second
	query := parsed.Query()
	for key, value := range map[string]string{
		"connect_timeout":  strconv.FormatInt(int64(seconds), 10),
		"application_name": applicationName,
	} {
		if !query.Has(key) {
			query.Set(key, value)
		}
	}
	parsed.RawQuery = query.Encode()
	return parsed.String(), nil
}
