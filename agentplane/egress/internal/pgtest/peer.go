// Package pgtest provides a scripted PostgreSQL peer for egress tests.
package pgtest

import (
	"crypto/tls"
	"io"
	"net"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgproto3"
)

type Script struct {
	RefuseTLS    bool
	StallTLS     bool // Accept SSLRequest without completing the TLS handshake.
	StartupError *pgproto3.ErrorResponse
	Key          pgproto3.BackendKeyData
	Password     string // Empty skips authentication.
	Accept       func()
	Startup      func(string, *pgproto3.StartupMessage)
	Cancel       func(pgproto3.CancelRequest)
}

func Start(t *testing.T, certificate tls.Certificate, script Script) uint16 {
	t.Helper()
	listener, err := net.ListenTCP("tcp", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		var peers sync.WaitGroup
		defer peers.Wait()
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			if script.Accept != nil {
				script.Accept()
			}
			peers.Add(1)
			go func() {
				defer peers.Done()
				defer conn.Close()
				_ = conn.SetDeadline(time.Now().Add(30 * time.Second))
				serve(conn, certificate, script)
			}()
		}
	}()
	t.Cleanup(func() {
		_ = listener.Close()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Error("scripted PostgreSQL peer did not stop")
		}
	})
	return uint16(listener.Addr().(*net.TCPAddr).Port)
}

func serve(conn net.Conn, certificate tls.Certificate, script Script) {
	message, err := pgproto3.NewBackend(conn, nil).ReceiveStartupMessage()
	if err != nil {
		return
	}
	if _, ok := message.(*pgproto3.SSLRequest); !ok {
		return
	}
	if script.RefuseTLS {
		_, _ = conn.Write([]byte{'N'})
		return
	}
	if _, err := conn.Write([]byte{'S'}); err != nil {
		return
	}
	if script.StallTLS {
		_, _ = io.Copy(io.Discard, conn)
		return
	}
	secured := tls.Server(conn, &tls.Config{Certificates: []tls.Certificate{certificate}})
	if err := secured.Handshake(); err != nil {
		return
	}
	backend := pgproto3.NewBackend(secured, secured)
	message, err = backend.ReceiveStartupMessage()
	if err != nil {
		return
	}
	switch m := message.(type) {
	case *pgproto3.CancelRequest:
		if script.Cancel != nil {
			script.Cancel(*m)
		}
		return
	case *pgproto3.StartupMessage:
		if script.StartupError != nil {
			backend.Send(script.StartupError)
			_ = backend.Flush()
			return
		}
		if script.Startup != nil {
			script.Startup(secured.ConnectionState().ServerName, m)
		}
		if script.Password != "" {
			backend.Send(&pgproto3.AuthenticationCleartextPassword{})
			if backend.Flush() != nil || backend.SetAuthType(pgproto3.AuthTypeCleartextPassword) != nil {
				return
			}
			reply, err := backend.Receive()
			if password, ok := reply.(*pgproto3.PasswordMessage); err != nil || !ok || password.Password != script.Password {
				return
			}
		}
		backend.Send(&pgproto3.AuthenticationOk{})
		backend.Send(&pgproto3.ParameterStatus{Name: "server_version", Value: "17.1"})
		backend.Send(&pgproto3.ParameterStatus{Name: "application_name", Value: m.Parameters["application_name"]})
		backend.Send(&script.Key)
		backend.Send(&pgproto3.ReadyForQuery{TxStatus: 'I'})
	default:
		return
	}
	for backend.Flush() == nil {
		message, err := backend.Receive()
		if err != nil {
			return
		}
		switch m := message.(type) {
		case *pgproto3.Bind:
			backend.Send(&pgproto3.DataRow{Values: m.Parameters})
		case *pgproto3.Query:
			backend.Send(&pgproto3.CommandComplete{CommandTag: []byte("SELECT 1")})
			backend.Send(&pgproto3.ReadyForQuery{TxStatus: 'I'})
		default:
			return
		}
	}
}
