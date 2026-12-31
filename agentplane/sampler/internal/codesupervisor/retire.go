package codesupervisor

import (
	"log/slog"
	"time"
)

func killAndReap(worker Worker, timeout time.Duration) {
	worker.Kill()
	deadline := time.NewTimer(timeout)
	defer deadline.Stop()
	select {
	case <-worker.Done():
	case <-deadline.C:
		slog.Warn("Code Mode worker did not exit within the reap timeout")
	}
}
