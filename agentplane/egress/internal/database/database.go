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

// OperationTimeout bounds each database operation and the wait for a connection.
const OperationTimeout = 2 * time.Second

// Open opens the egress database with bounded connects and socket I/O.
func Open(databaseURL, applicationName string, maxOpen, maxIdle int) (*sql.DB, error) {
	dsn, err := URL(databaseURL, applicationName)
	if err != nil {
		return nil, err
	}
	connector, err := pq.NewConnector(dsn)
	if err != nil {
		return nil, err
	}
	connector.Dialer(boundedDialer{})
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
	return boundedConn{Conn: conn}, nil
}

type boundedConn struct{ net.Conn }

func (c boundedConn) Read(buf []byte) (int, error) {
	if err := c.SetReadDeadline(time.Now().Add(OperationTimeout)); err != nil {
		return 0, err
	}
	return c.Conn.Read(buf)
}

func (c boundedConn) Write(buf []byte) (int, error) {
	if err := c.SetWriteDeadline(time.Now().Add(OperationTimeout)); err != nil {
		return 0, err
	}
	return c.Conn.Write(buf)
}

// URL adds the connect timeout and application name to a postgres URL unless it sets
// them. The URL is never part of an error: it carries the password.
func URL(databaseURL, applicationName string) (string, error) {
	parsed, err := url.Parse(databaseURL)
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
	query := parsed.Query()
	for key, value := range map[string]string{
		"connect_timeout":  strconv.Itoa(int(OperationTimeout.Seconds())),
		"application_name": applicationName,
	} {
		if !query.Has(key) {
			query.Set(key, value)
		}
	}
	parsed.RawQuery = query.Encode()
	return parsed.String(), nil
}
