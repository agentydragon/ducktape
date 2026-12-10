package relay

import (
	"context"
	"encoding/binary"
	"io"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"
)

func startTestPostgresRelay(t *testing.T, central *testCentralProxy, configure func(*config)) (*sidecar, string, <-chan error) {
	t.Helper()
	c := testSidecarConfig(central.listener.Addr().String(), central.client)
	c.PostgresListenAddress = "127.0.0.1:0"
	if configure != nil {
		configure(&c)
	}
	s, err := newSidecar(c)
	if err != nil {
		t.Fatalf("configure PostgreSQL relay: %v", err)
	}
	listener, err := net.Listen("tcp", c.PostgresListenAddress)
	if err != nil {
		t.Fatal(err)
	}
	s.postgresListener = listener
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		defer close(done)
		done <- s.servePostgres(ctx, listener)
	}()
	t.Cleanup(func() {
		cancel()
		s.stopProxy()
		select {
		case err := <-done:
			if err != nil {
				t.Errorf("PostgreSQL relay listener: %v", err)
			}
		case <-time.After(5 * time.Second):
			t.Error("PostgreSQL relay listener did not stop")
		}
	})
	return s, listener.Addr().String(), done
}

func TestPostgresRelayUsesFixedAuthenticatedRouteForEachConnection(t *testing.T) {
	central := startTestCentralProxy(t)
	_, address, _ := startTestPostgresRelay(t, central, nil)

	startup := make([]byte, 8)
	binary.BigEndian.PutUint32(startup[:4], uint32(len(startup)))
	binary.BigEndian.PutUint32(startup[4:], 196608)
	cancel := make([]byte, 16)
	binary.BigEndian.PutUint32(cancel[:4], uint32(len(cancel)))
	binary.BigEndian.PutUint32(cancel[4:8], 80877102)
	binary.BigEndian.PutUint32(cancel[8:12], 1234)
	binary.BigEndian.PutUint32(cancel[12:], 5678)

	for _, packet := range [][]byte{startup, cancel} {
		relayPostgresPacket(t, address, packet)
	}

	for range 2 {
		request := central.nextRequest(t)
		if request.method != http.MethodConnect || request.target != postgresAuthority || request.peer != central.peer {
			t.Fatalf("central PostgreSQL CONNECT = %+v", request)
		}
		for name, values := range request.headers {
			if name != "User-Agent" || len(values) != 1 || values[0] != "" {
				t.Errorf("unexpected CONNECT header %q = %q", name, values)
			}
		}
		if request.headers.Get("Proxy-Authorization") != "" || request.headers.Get(untrustedWorkloadTokenHeader) != "" {
			t.Fatalf("CONNECT carried caller credentials: %v", request.headers)
		}
	}
	if got := central.connections.Load(); got != 2 {
		t.Fatalf("central connections = %d, want one independent hop per PostgreSQL connection", got)
	}
}

func relayPostgresPacket(t *testing.T, address string, packet []byte) {
	t.Helper()
	client, err := net.DialTimeout("tcp", address, 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	if err := client.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatal(err)
	}
	if _, err := client.Write(packet); err != nil {
		t.Fatal(err)
	}
	response := make([]byte, len(packet))
	if _, err := io.ReadFull(client, response); err != nil {
		t.Fatalf("read relayed PostgreSQL bytes: %v", err)
	}
	if string(response) != string(packet) {
		t.Fatalf("relayed PostgreSQL bytes = %x, want %x", response, packet)
	}
}

func TestPostgresRelayFailsClosedWhenCentralRefuses(t *testing.T) {
	central := startTestCentralProxy(t)
	central.setRefuseTarget(postgresAuthority)
	_, address, _ := startTestPostgresRelay(t, central, nil)
	client, err := net.DialTimeout("tcp", address, 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	_ = client.SetDeadline(time.Now().Add(5 * time.Second))
	_, _ = client.Write([]byte("postgres startup bytes"))
	if _, err := client.Read(make([]byte, 1)); err == nil {
		t.Fatal("relay sent PostgreSQL bytes after the central proxy refused CONNECT")
	}
	request := central.nextRequest(t)
	if request.target != postgresAuthority {
		t.Fatalf("central refusal target = %q", request.target)
	}
}

func TestPostgresRelayBoundsCentralConnectHandshake(t *testing.T) {
	central := startTestCentralProxy(t)
	central.setStallTarget(postgresAuthority)
	_, address, _ := startTestPostgresRelay(t, central, func(c *config) {
		c.Proxy.ConnectHandshakeTimeoutSeconds = 1
	})
	client, err := net.DialTimeout("tcp", address, 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	_ = client.SetDeadline(time.Now().Add(5 * time.Second))
	_, _ = client.Write([]byte("postgres startup bytes"))
	central.nextRequest(t)
	if _, err := client.Read(make([]byte, 1)); err == nil {
		t.Fatal("client connection stayed open after the CONNECT handshake timed out")
	}
	select {
	case <-central.stallEnded:
	case <-time.After(5 * time.Second):
		t.Fatal("sidecar kept the central hop open after the configured timeout")
	}
}

func TestPostgresRelayShutdownClosesAndDrainsActiveConnections(t *testing.T) {
	central := startTestCentralProxy(t)
	s, address, done := startTestPostgresRelay(t, central, nil)
	client, err := net.DialTimeout("tcp", address, 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	_ = client.SetDeadline(time.Now().Add(5 * time.Second))
	if _, err := client.Write([]byte("startup")); err != nil {
		t.Fatal(err)
	}
	if _, err := io.ReadFull(client, make([]byte, len("startup"))); err != nil {
		t.Fatal(err)
	}
	central.nextRequest(t)
	s.stopProxy()
	if _, err := client.Read(make([]byte, 1)); err == nil {
		t.Fatal("active PostgreSQL client remained connected after sidecar shutdown")
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("PostgreSQL listener shutdown: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("PostgreSQL connections did not drain after shutdown")
	}
	s.activeMu.Lock()
	defer s.activeMu.Unlock()
	if len(s.active) != 0 {
		t.Fatalf("active sidecar connections after shutdown = %d", len(s.active))
	}
}

func TestPostgresListenerSetupFailurePreventsSidecarStartup(t *testing.T) {
	central := startTestCentralProxy(t)
	occupied, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer occupied.Close()
	c := testSidecarConfig(central.listener.Addr().String(), central.client)
	c.PostgresListenAddress = occupied.Addr().String()
	s, err := newSidecar(c)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.run(context.Background()); err == nil || !strings.Contains(err.Error(), "start PostgreSQL relay listener") {
		t.Fatalf("sidecar startup error = %v, want PostgreSQL listener bind failure", err)
	}
}
