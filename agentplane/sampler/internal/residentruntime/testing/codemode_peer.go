package testing

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/testing/listenertest"
	"github.com/bazelbuild/rules_go/go/runfiles"

	"github.com/agentydragon/ducktape/agentplane/env/jsonrpc"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/codemode"
)

// codeModePeerRlocation is set by x_defs to the codemodepeer binary. The manager spawns it as the
// host process: a small binary starts well inside the manager's handshake budget, where
// re-executing the race-instrumented test binary did not on a loaded executor.
var codeModePeerRlocation string

type CodeModePeer struct {
	input     io.ReadCloser
	output    io.WriteCloser
	writeMu   sync.Mutex
	closeOnce sync.Once
	Frames    chan PeerFrame
	closed    chan struct{}
	// acknowledge lists the offered optional capabilities this host supports.
	acknowledge []string
	dumpWaits   func(testing.TB, string)
}

func newCodeModePeer(connection net.Conn, acknowledge []string) *CodeModePeer {
	peer := &CodeModePeer{input: connection, output: connection, Frames: make(chan PeerFrame, 32), closed: make(chan struct{}), acknowledge: acknowledge}
	return peer
}

func (p *CodeModePeer) serve(t *testing.T) {
	payload, err := readHostFrame(p.input)
	if err != nil {
		return
	}
	var hello codemode.Hello
	if jsonrpc.UnmarshalObject(payload, &hello) != nil || hello.Type != "connection/hello" {
		return
	}
	granted := []string{}
	for _, capability := range hello.OptionalCapabilities {
		if slices.Contains(p.acknowledge, capability) {
			granted = append(granted, capability)
		}
	}
	_ = p.Send(codemode.Frame{Type: codemode.Ready, SelectedVersion: 1, Capabilities: granted})
	for {
		payload, err = readHostFrame(p.input)
		if err != nil {
			return
		}
		var frame PeerFrame
		if err := jsonrpc.UnmarshalObject(payload, &frame); err != nil {
			t.Errorf("invalid Code Mode frame: %v", err)
			return
		}
		if frame.Type == "operation/request" {
			if err := jsonrpc.UnmarshalObject(frame.Request, &frame.Operation); err != nil {
				t.Errorf("invalid Code Mode operation: %v", err)
				return
			}
		}
		select {
		case p.Frames <- frame:
		default:
			t.Errorf("Code Mode peer queue full, lost %s frame", frame.Type)
		}
		if frame.Operation.Method != "session/open" {
			continue
		}
		value, _ := json.Marshal(codemode.HostResponse{Type: "session/ready", SessionID: frame.Operation.SessionID})
		_ = p.Send(codemode.Frame{Type: codemode.Response, ID: &frame.ID, Result: &codemode.WireResult{Status: "ok", Value: value}})
	}
}

func (p *CodeModePeer) Send(value any) error {
	payload, err := json.Marshal(value)
	if err != nil {
		return err
	}
	p.writeMu.Lock()
	defer p.writeMu.Unlock()
	return writeHostFrame(p.output, payload)
}

func (p *CodeModePeer) SendDelegate(id int64, sessionID string) error {
	return p.SendNotification(id, sessionID, "cell-1", " ")
}

func (p *CodeModePeer) SendNotification(id int64, sessionID, cellID, text string) error {
	return p.Send(codemode.Frame{
		Type: codemode.DelegateRequest, ID: &id, SessionID: sessionID,
		Request: &codemode.Delegate{Type: "notification/send", CallID: "exec-call", CellID: cellID, Text: text},
	})
}

func (p *CodeModePeer) Crash() {
	_ = p.output.Close()
}

func (p *CodeModePeer) Close() error {
	p.closeOnce.Do(func() {
		_ = p.input.Close()
		_ = p.output.Close()
		close(p.closed)
	})
	return nil
}

func NewCodeModeManager(t *testing.T, rpcTimeout, maxYieldTime time.Duration, dumpWaits func(testing.TB, string), acknowledge ...string) (*codemode.Manager, func() []*CodeModePeer, string) {
	t.Helper()
	listener := listenertest.Loopback(t)
	directory := t.TempDir()
	binary := filepath.Join(directory, "host")
	peerBinary, err := runfiles.Rlocation(codeModePeerRlocation)
	if err != nil {
		t.Fatal(err)
	}
	script := fmt.Sprintf("#!/bin/sh\nCODEMODE_TEST_PEER=%s exec %q \"$@\"\n", listener.Addr(), peerBinary)
	if err := os.WriteFile(binary, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	manager := codemode.NewManager(context.Background(), binary, directory, rpcTimeout, maxYieldTime, 256)
	var mu sync.Mutex
	var peers []*CodeModePeer
	go func() {
		for {
			connection, err := listener.Accept()
			if err != nil {
				return
			}
			peer := newCodeModePeer(connection, acknowledge)
			peer.dumpWaits = dumpWaits
			mu.Lock()
			peers = append(peers, peer)
			mu.Unlock()
			go peer.serve(t)
		}
	}()
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = manager.Close(ctx)
		if t.Failed() {
			RetainFailedCodeModeHostLog(t, directory)
		}
		mu.Lock()
		defer mu.Unlock()
		for _, peer := range peers {
			_ = peer.Close()
		}
	})
	return manager, func() []*CodeModePeer {
		mu.Lock()
		defer mu.Unlock()
		return append([]*CodeModePeer(nil), peers...)
	}, directory
}

func RetainFailedCodeModeHostLog(t *testing.T, directory string) {
	t.Helper()
	outputs := os.Getenv("TEST_UNDECLARED_OUTPUTS_DIR")
	if outputs == "" {
		return
	}
	logPath := filepath.Join(directory, "code-mode-host.log")
	log, err := os.ReadFile(logPath)
	if err != nil {
		t.Logf("read failed Code Mode host stderr log: %v", err)
		return
	}
	if err := os.MkdirAll(outputs, 0o750); err != nil {
		t.Logf("create undeclared test output directory: %v", err)
		return
	}
	testName := strings.NewReplacer("/", "_", " ", "_").Replace(t.Name())
	name := testName + "-" + filepath.Base(directory) + "-code-mode-host.log"
	if err := os.WriteFile(filepath.Join(outputs, name), log, 0o640); err != nil {
		t.Logf("write failed Code Mode host stderr log: %v", err)
	}
}

// PeerFrame records a client frame at the test host. Keep the original operation
// payload for assertions about fields beyond the method and session. Decode
// the routing fields independently so a changed client JSON tag breaks the test.
type PeerFrame struct {
	Type      string                  `json:"type"`
	ID        int64                   `json:"id"`
	Result    codemode.DelegateResult `json:"result"`
	Request   json.RawMessage         `json:"request"`
	Operation struct {
		Method    string `json:"method"`
		SessionID string `json:"sessionId"`
	} `json:"-"`
}

func ReceiveCodeOperationRequest(t *testing.T, peer *CodeModePeer, sessionID, method string) PeerFrame {
	t.Helper()
	request, ok := ReceiveCodeOperationRequestBefore(t, peer, sessionID, method, time.After(3*time.Second))
	if !ok {
		t.Fatalf("session %q did not issue %s", sessionID, method)
	}
	return request
}

// ReceiveCodeOperationRequestBefore returns the next request for method, or false once abandon is
// ready. A caller that also owns the producer passes its completion, so a slow producer is waited
// for and one that returned without issuing the request is reported at once.
func ReceiveCodeOperationRequestBefore[T any](t *testing.T, peer *CodeModePeer, sessionID, method string, abandon <-chan T) (PeerFrame, bool) {
	t.Helper()
	for {
		select {
		case frame := <-peer.Frames:
			if frame.Type == "operation/request" && frame.Operation.Method == method && (sessionID == "" || frame.Operation.SessionID == sessionID) {
				return frame, true
			}
		case <-abandon:
			return PeerFrame{}, false
		}
	}
}

func readHostFrame(reader io.Reader) ([]byte, error) {
	var size uint32
	if err := binary.Read(reader, binary.LittleEndian, &size); err != nil {
		return nil, err
	}
	data := make([]byte, int(size))
	_, err := io.ReadFull(reader, data)
	return data, err
}

func writeHostFrame(writer io.Writer, payload []byte) error {
	if err := binary.Write(writer, binary.LittleEndian, uint32(len(payload))); err != nil {
		return err
	}
	_, err := io.Copy(writer, strings.NewReader(string(payload)))
	return err
}

func ReceiveDelegateResponse(t *testing.T, peer *CodeModePeer, wantID int64, wantStatus string) codemode.DelegateResult {
	t.Helper()
	deadline := time.After(3 * time.Second)
	for {
		select {
		case response := <-peer.Frames:
			if response.Type != "delegate/response" {
				continue
			}
			if response.ID != wantID || response.Result.Status != wantStatus {
				t.Fatalf("delegate response=%+v, want id=%d status=%q", response, wantID, wantStatus)
			}
			return response.Result
		case <-deadline:
			reason := fmt.Sprintf("nested-tool-%d-timeout", wantID)
			if peer.dumpWaits != nil {
				peer.dumpWaits(t, reason)
			}
			DumpGoroutines(t, reason)
			t.Fatalf("nested tool %d did not respond", wantID)
		}
	}
}
