package native

import (
	"bytes"
	"context"
	"fmt"
	"time"
)

// PageRequest uses a byte offset across all streams. A start waits for closure
// or output beyond the first page; a read waits for MinBytes (one by default).
type PageRequest struct {
	Offset       uint64
	MaxBytes     int
	MinBytes     int
	Wait         time.Duration
	WaitForClose bool
}

// OutputPage keeps chunks in byte cursor order, even across streams. Closed means
// no more output can arrive; More means retained bytes remain after NextOffset.
type OutputPage struct {
	ExitReason               ExitReason
	Chunks                   []Chunk
	Full                     bool // The page exhausted its byte budget.
	NextOffset, SkippedBytes uint64
	More, Exited, Closed     bool
	ExitCode                 *int
	Failure                  *string
}

// ReadPage can split a native chunk. The sequence-based Read API must always
// consume whole chunks to keep its callers' sequence cursors valid.
func (s *Session) ReadPage(ctx context.Context, id string, req PageRequest) (OutputPage, error) {
	if req.MinBytes < 0 || req.MinBytes > req.MaxBytes || req.MaxBytes <= 0 || req.MaxBytes > int(s.server.limits.GetMaxReadBytes()) || req.Wait < 0 {
		return OutputPage{}, fmt.Errorf("%w: invalid output page limits", ErrInvalidRequest)
	}
	p, err := s.get(id)
	if err != nil {
		return OutputPage{}, err
	}
	deadline := time.Now().Add(req.Wait)
	timer := time.NewTimer(req.Wait)
	defer timer.Stop()
	for {
		if err := ctx.Err(); err != nil {
			return OutputPage{}, err
		}
		p.mu.Lock()
		if p.outputDisabled {
			p.mu.Unlock()
			return OutputPage{}, ErrUnknownProcess
		}
		end := p.outputOffset + uint64(p.bytes)
		if req.Offset > end {
			p.mu.Unlock()
			return OutputPage{}, fmt.Errorf("%w: offset beyond process output", ErrInvalidRequest)
		}
		available := end - req.Offset
		// At exactly one page the next pipe chunk can still arrive within
		// the start wait. Leave the extra byte for the next cursor.
		if p.closed || p.failure != nil || available > uint64(req.MaxBytes) ||
			(!req.WaitForClose && available >= uint64(max(1, req.MinBytes))) || !time.Now().Before(deadline) {
			page := p.outputPageLocked(req, end)
			p.mu.Unlock()
			return page, nil
		}
		changed := p.changed
		p.mu.Unlock()
		select {
		case <-changed:
		case <-timer.C:
		case <-ctx.Done():
			return OutputPage{}, ctx.Err()
		}
	}
}

func (p *process) outputPageLocked(req PageRequest, end uint64) OutputPage {
	start := max(req.Offset, p.outputOffset)
	count := min(end-start, uint64(req.MaxBytes))
	page := OutputPage{
		NextOffset: start + count, SkippedBytes: start - req.Offset, More: start+count < end,
		ExitReason: p.exitReason, Exited: p.exited, Closed: p.closed, ExitCode: p.exitCode, Failure: p.failure,
	}
	skip := int(start - p.outputOffset)
	remaining := int(count)
	for _, chunk := range p.chunks {
		if remaining == 0 {
			break
		}
		if skip >= len(chunk.Data) {
			skip -= len(chunk.Data)
			continue
		}
		data := chunk.Data[skip:min(len(chunk.Data), skip+remaining)]
		chunk.Data = bytes.Clone(data)
		page.Chunks = append(page.Chunks, chunk)
		remaining -= len(data)
		skip = 0
	}
	page.Full = count == uint64(req.MaxBytes)
	return page
}
