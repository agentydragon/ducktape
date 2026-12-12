package codemode

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/testing/eventually"
)

func TestHostCloseKillsProcessGroupDescendants(t *testing.T) {
	directory := t.TempDir()
	marker := filepath.Join(directory, "child.pid")
	binary := filepath.Join(directory, "host")
	script := fmt.Sprintf("#!/bin/sh\nsleep 60 &\nprintf '%%s\\n' \"$!\" > %q\nexit 0\n", marker)
	if err := os.WriteFile(binary, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}

	host, err := StartProcess(context.Background(), binary, filepath.Join(directory, "host.log"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = host.Close() })
	// The shell creates the marker before printf finishes writing it.
	select {
	case <-host.Done():
		if err := host.Wait(); err != nil {
			t.Fatalf("host leader exited with error: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("host leader did not exit")
	}
	data, err := os.ReadFile(marker)
	if err != nil {
		t.Fatal(err)
	}
	childPIDText := string(data)
	childPID, err := strconv.Atoi(strings.TrimSpace(childPIDText))
	if err != nil {
		t.Fatalf("parse child PID %q: %v", childPIDText, err)
	}
	if !processGroupMemberRunning(childPID) {
		t.Fatal("test descendant exited before host cleanup")
	}

	if err := host.Close(); err != nil {
		t.Fatal(err)
	}
	eventually.Within(t, 2*time.Second, func() (bool, string) {
		return !processGroupMemberRunning(childPID), fmt.Sprintf("descendant process %d survived host process-group kill", childPID)
	})
}

func processGroupMemberRunning(pid int) bool {
	data, err := os.ReadFile(filepath.Join("/proc", strconv.Itoa(pid), "stat"))
	if errors.Is(err, os.ErrNotExist) {
		return false
	}
	if err != nil {
		return true
	}
	endCommand := strings.LastIndexByte(string(data), ')')
	if endCommand < 0 {
		return true
	}
	fields := strings.Fields(string(data)[endCommand+1:])
	return len(fields) == 0 || (fields[0] != "Z" && fields[0] != "X")
}
