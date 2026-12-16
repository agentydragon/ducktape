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

type scanPhase struct {
	total, done uint64
	elapsed     time.Duration
}

type SessionOutcome int

const (
	SessionScanned SessionOutcome = iota
	SessionSkipped
	SessionFailed
	scanSessionOutcomeCount
)

// Scan reports one sequential bulk scan. Each phase estimates its remaining
// time from its measured cursor throughput. The heartbeat also runs during guard waits.
type Scan struct {
	logger            *slog.Logger
	message, byteAttr string
	started           time.Time
	stop, done        chan struct{}
	mu                sync.Mutex
	last              time.Time
	phases            []scanPhase
	sessions          [scanSessionOutcomeCount]uint64
	scannedBytes      int64
	savedBytes        int64
}

// Start takes opening work estimates from Session metadata. Pass one total
// per sequential phase and include one unit per Session in the first phase.
func Start(ctx context.Context, service string, apply bool, totals ...uint64) *Scan {
	return start(ctx, service, apply, "HTTP cleanup progress", "payload_bytes_saved", totals...)
}

// StartJournal measures preview work in Sessions and apply work in reviewed
// entries plus one unit per Session. Preview bytes are unprotected candidates.
func StartJournal(ctx context.Context, apply bool, total uint64) *Scan {
	attr := "candidate_encoded_bytes"
	if apply {
		attr = "removed_encoded_bytes"
	}
	return start(ctx, "central-sampler", apply, "sampler journal progress", attr, total)
}

func start(ctx context.Context, service string, apply bool, message, byteAttr string, totals ...uint64) *Scan {
	now := time.Now()
	p := &Scan{
		logger:  slog.With("service", service, "apply", apply),
		message: message, byteAttr: byteAttr,
		started: now, last: now,
		stop: make(chan struct{}), done: make(chan struct{}),
	}
	for _, total := range totals {
		p.phases = append(p.phases, scanPhase{total: total})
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
func (p *Scan) Advance(phase int, units uint64, scannedBytes, savedBytes int64) {
	if p == nil {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.advance(phase, units)
	p.scannedBytes += scannedBytes
	p.savedBytes += savedBytes
}

func (p *Scan) FinishSession(outcome SessionOutcome) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.advance(0, 1)
	p.sessions[outcome]++
}

func (p *Scan) advance(phase int, units uint64) {
	now := time.Now()
	p.phases[phase].done += units
	p.phases[phase].elapsed += now.Sub(p.last)
	p.last = now
}

// Close emits the final counters after the scan loop exits, including on error.
func (p *Scan) Close(ctx context.Context) {
	close(p.stop)
	<-p.done
	p.log(ctx, true)
}

func (p *Scan) log(ctx context.Context, ended bool) {
	p.mu.Lock()
	total, done, phaseElapsed := scanTotals(p.phases)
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
	if !ended && done > 0 && phaseElapsed > 0 {
		if remaining := estimateScanSeconds(p.phases, phaseElapsed.Seconds()/float64(done)); remaining > 0 {
			attrs = append(attrs, slog.Float64("estimated_remaining_seconds", math.Ceil(remaining)))
		}
	}
	p.mu.Unlock()
	p.logger.LogAttrs(ctx, slog.LevelInfo, p.message, attrs...)
}

func scanTotals(phases []scanPhase) (total, done uint64, elapsed time.Duration) {
	for _, phase := range phases {
		total += phase.total
		done += phase.done
		elapsed += phase.elapsed
	}
	return total, done, elapsed
}

func estimateScanSeconds(phases []scanPhase, fallbackSecondsPerUnit float64) float64 {
	var remaining float64
	for _, phase := range phases {
		if phase.done >= phase.total {
			continue
		}
		secondsPerUnit := fallbackSecondsPerUnit
		if phase.done > 0 {
			secondsPerUnit = phase.elapsed.Seconds() / float64(phase.done)
		}
		remaining += float64(phase.total-phase.done) * secondsPerUnit
	}
	return remaining
}
