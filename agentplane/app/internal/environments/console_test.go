package environments

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"
	"github.com/agentydragon/ducktape/agentplane/testing/channeltest"
	"k8s.io/client-go/rest"
	kvcorev1 "kubevirt.io/client-go/kubevirt/typed/core/v1"
)

func target() *identitypb.EnvironmentTarget {
	return &identitypb.EnvironmentTarget{Namespace: "environment-ns", Name: "environment-vmi", Uid: "environment-uid"}
}

func consoleConnector(t *testing.T, handler http.HandlerFunc) *ConsoleConnector {
	return withInstance(t, handler, func(int32) (string, string) { return "instance", target().Uid })
}

func withInstance(t *testing.T, attach http.HandlerFunc, metadata func(int32) (string, string)) *ConsoleConnector {
	var reads atomic.Int32
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/console") {
			attach(w, r)
			return
		}
		uid, owner := metadata(reads.Add(1))
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"apiVersion":"kubevirt.io/v1","kind":"VirtualMachineInstance","metadata":{"name":"environment-vmi","namespace":"environment-ns","uid":%q,"labels":{"agentplane.allegedly.works/environment-uid":%q}}}`, uid, owner)
	})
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
		if !strings.HasSuffix(request.URL.Path, "/namespaces/environment-ns/virtualmachineinstances/environment-vmi/console") || request.Header.Get("Authorization") != "Bearer test-token" {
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
	stream, err := connector.Open(ctx, target())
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
	channeltest.ClosedWithin(t, 2*time.Second, disconnected, "console disconnect after cancellation")
}

func TestConsoleConnectorReportsKubeVirtRefusalAsUnavailable(t *testing.T) {
	connector := consoleConnector(t, func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "console in use", http.StatusConflict)
	})
	_, err := connector.Open(t.Context(), target())
	var unavailable *ConsoleUnavailableError
	if !errors.As(err, &unavailable) || unavailable.Status != 409 ||
		unavailable.Error() != "Environment environment-vmi has no attachable VM console: Kubernetes answered 409" {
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
	if _, err := connector.Open(ctx, target()); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled console attach = %v", err)
	}
}

func TestConsoleRefusesReplacementBeforeAttach(t *testing.T) {
	c := withInstance(t, func(w http.ResponseWriter, r *http.Request) {
		t.Error("attached to replacement")
		w.WriteHeader(http.StatusForbidden)
	}, func(int32) (string, string) { return "instance", "replacement" })
	if stream, err := c.Open(t.Context(), target()); err == nil || stream != nil {
		t.Fatal("returned a replacement console")
	}
}

func TestConsoleDiscardsStreamWhenInstanceChangesDuringAttach(t *testing.T) {
	closed := make(chan struct{})
	c := withInstance(t, func(w http.ResponseWriter, r *http.Request) {
		ws, err := kvcorev1.NewUpgrader().Upgrade(w, r, nil)
		if err != nil {
			t.Error(err)
			return
		}
		defer ws.Close()
		_, _, _ = ws.ReadMessage()
		close(closed)
	}, func(i int32) (string, string) { return fmt.Sprint(i), target().Uid })
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if stream, err := c.Open(ctx, target()); err == nil || stream != nil {
		t.Fatal("returned an unverified stream")
	}
	select {
	case <-closed:
	case <-ctx.Done():
		t.Fatal("unverified console remained attached")
	}
}
