// Package progress reports the progress of guarded maintenance scans.
package progress

import (
	"context"
	"log/slog"
	"math"
	"sync"
	"time"
)

const scanProgressInterval = 30 * time.Second

type SessionOutcome int

const (
	SessionScanned SessionOutcome = iota
	SessionSkipped
	SessionFailed
	scanSessionOutcomeCount
)

// Scan reports one sequential preview or apply, including guard waits.
type Scan struct {
	logger           *slog.Logger
	byteAttr         string
	started          time.Time
	stop, done       chan struct{}
	mu               sync.Mutex
	total, completed uint64
	sessions         [scanSessionOutcomeCount]uint64
	scannedBytes     int64
	savedBytes       int64
}

// Start reports one service's journal scan. Preview work is measured in Sessions and apply work
// in the command's own units plus one per Session. Preview bytes are unwritten candidates.
func Start(ctx context.Context, service string, apply bool, total uint64) *Scan {
	attr := "candidate_encoded_bytes"
	if apply {
		attr = "removed_encoded_bytes"
	}
	p := &Scan{
		logger:   slog.With("service", service, "apply", apply),
		byteAttr: attr, started: time.Now(), total: total,
		stop: make(chan struct{}), done: make(chan struct{}),
	}
	p.log(ctx, false)
	go func() {
		defer close(p.done)
		ticker := time.NewTicker(scanProgressInterval)
		defer ticker.Stop()
		for {
			select {
			case <-ticker.C:
				p.log(ctx, false)
			case <-p.stop:
				return
			}
		}
	}()
	return p
}

// Advance credits work once after a scan has moved past its source batch.
func (p *Scan) Advance(units uint64, scannedBytes, savedBytes int64) {
	if p == nil {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.completed += units
	p.scannedBytes += scannedBytes
	p.savedBytes += savedBytes
}

func (p *Scan) FinishSession(outcome SessionOutcome) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.completed++
	p.sessions[outcome]++
}

// Close emits the final counters after the scan loop exits, including on error.
func (p *Scan) Close(ctx context.Context) {
	close(p.stop)
	<-p.done
	p.log(ctx, true)
}

func (p *Scan) log(ctx context.Context, ended bool) {
	p.mu.Lock()
	total, done := p.total, p.completed
	elapsed := time.Since(p.started).Seconds()
	attrs := []slog.Attr{
		slog.Bool("scan_ended", ended),
		slog.Float64("elapsed_seconds", math.Round(elapsed)),
		slog.Uint64("sessions_scanned", p.sessions[SessionScanned]),
		slog.Uint64("sessions_skipped", p.sessions[SessionSkipped]),
		slog.Uint64("sessions_failed", p.sessions[SessionFailed]),
		slog.Uint64("scan_units_done", done),
		slog.Uint64("scan_units_estimated_total", total),
		slog.Int64("scanned_payload_bytes", p.scannedBytes),
		slog.Int64(p.byteAttr, p.savedBytes),
	}
	if p.scannedBytes > 0 && elapsed > 0 {
		attrs = append(attrs, slog.Float64("scanned_payload_bytes_per_second", math.Round(float64(p.scannedBytes)/elapsed)))
	}
	if !ended && done > 0 && done < total && elapsed > 0 {
		remaining := elapsed * float64(total-done) / float64(done)
		attrs = append(attrs, slog.Float64("estimated_remaining_seconds", math.Ceil(remaining)))
	}
	p.mu.Unlock()
	p.logger.LogAttrs(ctx, slog.LevelInfo, "journal maintenance progress", attrs...)
}
