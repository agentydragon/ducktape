//go:build linux

package codesupervisor

import (
	"bufio"
	"context"
	"io"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
)

const workerMemorySampleInterval = 250 * time.Millisecond

// The Rust worker and this launcher ship in the same image. These exit
// codes describe setup failures before any user JavaScript runs.
const (
	workerSeccompSetupExit  = 70
	workerLandlockSetupExit = 71
)

func processExitReason(status syscall.WaitStatus) string {
	switch {
	case status.Signaled():
		switch status.Signal() {
		case syscall.SIGKILL:
			return "sigkill"
		case syscall.SIGSYS:
			return "sigsys"
		default:
			return "signal"
		}
	case status.ExitStatus() == 0:
		return "exited"
	case status.ExitStatus() == workerSeccompSetupExit:
		return "seccomp_setup"
	case status.ExitStatus() == workerLandlockSetupExit:
		return "landlock_setup"
	default:
		return "exit_error"
	}
}

// sampleWorkerMemory opens the proc file while the child is still owned and
// keeps that descriptor until the sampler exits. It never reopens by PID.
func sampleWorkerMemory(pid int, done <-chan struct{}) <-chan int64 {
	result := make(chan int64, 1)
	f, err := os.Open("/proc/" + strconv.Itoa(pid) + "/smaps_rollup")
	if err != nil {
		result <- 0
		return result
	}
	go func() {
		defer f.Close()
		ticker := time.NewTicker(workerMemorySampleInterval)
		defer ticker.Stop()
		var peak int64
		for {
			if _, err := f.Seek(0, io.SeekStart); err != nil {
				break
			}
			bytes, ok := readPSS(f)
			if !ok {
				break
			}
			peak = max(peak, bytes)
			select {
			case <-done:
				result <- peak
				return
			case <-ticker.C:
			}
		}
		result <- peak
	}()
	return result
}

func readPSS(r io.Reader) (int64, bool) {
	scanner := bufio.NewScanner(r)
	for scanner.Scan() {
		fields := strings.Fields(scanner.Text())
		if len(fields) == 3 && fields[0] == "Pss:" && fields[2] == "kB" {
			kib, err := strconv.ParseInt(fields[1], 10, 54)
			return kib * 1024, err == nil && kib > 0
		}
	}
	return 0, false
}

func (m *instruments) observeProcessExit(ctx context.Context, cmd *exec.Cmd, pss int64) {
	reason := "unknown"
	if cmd.ProcessState != nil {
		if status, ok := cmd.ProcessState.Sys().(syscall.WaitStatus); ok {
			reason = processExitReason(status)
		}
	}
	m.workerExits.Add(ctx, 1, metric.WithAttributes(attribute.String("reason", reason)))
	if pss > 0 {
		m.workerPSS.Record(ctx, pss)
	}
}
