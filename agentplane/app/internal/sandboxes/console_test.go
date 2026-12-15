package sandboxes

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"k8s.io/client-go/rest"
	kvcorev1 "kubevirt.io/client-go/kubevirt/typed/core/v1"
)

func consoleConnector(t *testing.T, handler http.HandlerFunc) *ConsoleConnector {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	connector, err := NewConsoleConnector(&rest.Config{Host: server.URL, BearerToken: "test-token"})
	if err != nil {
		t.Fatal(err)
	}
	return connector
}

func TestConsoleConnectorReadsBinaryFramesAndCancelsIdleAttach(t *testing.T) {
	output := []byte("console output\x00\xff")
	disconnected := make(chan struct{})
	connector := consoleConnector(t, func(w http.ResponseWriter, request *http.Request) {
		if !strings.HasSuffix(request.URL.Path, "/namespaces/sandbox-ns/virtualmachineinstances/sandbox-vmi/console") || request.Header.Get("Authorization") != "Bearer test-token" {
			t.Errorf("unexpected console attach %s or missing client credentials", request.URL.Path)
			http.Error(w, "refused", http.StatusForbidden)
			return
		}
		ws, err := kvcorev1.NewUpgrader().Upgrade(w, request, nil)
		if err != nil {
			t.Error(err)
			return
		}
		defer ws.Close()
		if _, err := kvcorev1.CopyTo(ws, bytes.NewReader(output)); err != nil {
			t.Error(err)
			return
		}
		if _, _, err := ws.ReadMessage(); err == nil {
			t.Error("received input on an output-only console")
		}
		close(disconnected)
	})
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	stream, err := connector.Open(ctx, "sandbox-ns", "sandbox-vmi")
	if err != nil {
		t.Fatal(err)
	}
	defer stream.Close()
	got := make([]byte, len(output))
	if _, err := io.ReadFull(stream, got); err != nil || !bytes.Equal(got, output) {
		t.Fatalf("console output=%q err=%v", got, err)
	}

	read := make(chan error, 1)
	go func() {
		_, err := stream.Read(got)
		read <- err
	}()
	cancel()
	select {
	case err := <-read:
		if err == nil {
			t.Fatal("read succeeded after cancellation")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("cancellation left the console reader blocked")
	}
	select {
	case <-disconnected:
	case <-time.After(2 * time.Second):
		t.Fatal("console still attached after cancellation")
	}
}

func TestConsoleConnectorReportsKubeVirtRefusalAsUnavailable(t *testing.T) {
	connector := consoleConnector(t, func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "console in use", http.StatusConflict)
	})
	_, err := connector.Open(t.Context(), "sandbox-ns", "sandbox-vmi")
	var unavailable *ConsoleUnavailableError
	if !errors.As(err, &unavailable) || unavailable.Status != 409 ||
		unavailable.Error() != "sandbox sandbox-vmi has no attachable VM console: Kubernetes answered 409" {
		t.Fatalf("console refusal = %v", err)
	}
}

func TestConsoleConnectorHonorsCanceledContextBeforeAttach(t *testing.T) {
	connector := consoleConnector(t, func(w http.ResponseWriter, _ *http.Request) {
		t.Error("canceled attach reached KubeVirt")
		http.Error(w, "unexpected request", http.StatusBadRequest)
	})
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := connector.Open(ctx, "sandbox-ns", "sandbox-vmi"); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled console attach = %v", err)
	}
}
