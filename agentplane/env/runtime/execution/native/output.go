package native

import (
	"context"
	"fmt"
	"time"
	"unicode/utf8"
)

// PageRequest uses a byte offset across all streams. A start waits for closure
// or a full page; a subsequent read can return on the first available byte.
type PageRequest struct {
	Offset       uint64
	MaxBytes     int
	Wait         time.Duration
	WaitForClose bool
}

// OutputPage separates stream contents while sharing one budget. Closed means
// no more output can arrive; More means retained bytes remain after NextOffset.
type OutputPage struct {
	Stdout, Stderr, PTY      []byte
	NextOffset, SkippedBytes uint64
	More, Exited, Closed     bool
	ExitCode                 *int
	Failure                  *string
}

// ReadPage can split a native chunk. The sequence-based Read API must always
// consume whole chunks to keep its callers' sequence cursors valid.
func (s *Session) ReadPage(ctx context.Context, id string, req PageRequest) (OutputPage, error) {
	if req.MaxBytes <= 0 || req.MaxBytes > int(s.server.limits.GetMaxReadBytes()) || req.Wait < 0 {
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
		if p.closed || p.failure != nil || available >= uint64(req.MaxBytes) ||
			(!req.WaitForClose && available > 0) || !time.Now().Before(deadline) {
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
		Exited: p.exited, Closed: p.closed, ExitCode: p.exitCode, Failure: p.failure,
	}
	skip := int(start - p.outputOffset)
	remaining := int(count)
	// Keep a single byte cursor across the two streams. A read syscall, like
	// the page budget, can split a multibyte character.
	var safeOut, safeErr int
	for _, chunk := range p.chunks {
		if remaining == 0 {
			break
		}
		if skip >= len(chunk.Data) {
			skip -= len(chunk.Data)
			continue
		}
		data := chunk.Data[skip:min(len(chunk.Data), skip+remaining)]
		switch chunk.Stream {
		case "stdout":
			page.Stdout = append(page.Stdout, data...)
		case "stderr":
			page.Stderr = append(page.Stderr, data...)
		case "pty":
			page.PTY = append(page.PTY, data...)
		}
		if len(page.PTY) == 0 {
			outTail, errTail := partialRune(page.Stdout), partialRune(page.Stderr)
			if outTail == 0 && errTail == 0 {
				safeOut, safeErr = len(page.Stdout), len(page.Stderr)
			} else if chunk.Stream == "stdout" && errTail == 0 && outTail <= len(data) {
				safeOut, safeErr = len(page.Stdout)-outTail, len(page.Stderr)
			} else if chunk.Stream == "stderr" && outTail == 0 && errTail <= len(data) {
				safeOut, safeErr = len(page.Stdout), len(page.Stderr)-errTail
			}
		}
		remaining -= len(data)
		skip = 0
	}
	if (page.More || !page.Closed) && len(page.PTY) == 0 && safeOut+safeErr < int(count) && (safeOut+safeErr > 0 || count < uint64(req.MaxBytes)) {
		page.Stdout = page.Stdout[:safeOut]
		page.Stderr = page.Stderr[:safeErr]
		page.NextOffset = start + uint64(safeOut+safeErr)
		page.More = true
	}
	return page
}

func partialRune(b []byte) int {
	for n := 1; n <= min(len(b), utf8.UTFMax); n++ {
		suffix := b[len(b)-n:]
		if utf8.RuneStart(suffix[0]) {
			if !utf8.FullRune(suffix) {
				return n
			}
			break
		}
	}
	return 0
}
