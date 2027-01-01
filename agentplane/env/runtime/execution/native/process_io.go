package native

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"sync"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

type Chunk struct {
	Seq    uint64
	Stream string
	Data   []byte
}
type ReadResult struct {
	Chunks    []Chunk
	NextSeq   uint64
	Exited    bool
	ExitCode  *int
	Closed    bool
	Failure   *string
	ExitSeq   *uint64
	ClosedSeq *uint64
}

// openPTY allocates and unlocks a Linux pseudoterminal pair.
func openPTY() (*os.File, *os.File, error) {
	// Explicit nonblocking mode keeps Fd from switching the master to blocking
	// mode for the ioctl calls. Closing it must interrupt blocked reads and writes.
	master, err := os.OpenFile("/dev/ptmx", os.O_RDWR|syscall.O_NOCTTY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, nil, err
	}
	if err := unix.IoctlSetPointerInt(int(master.Fd()), unix.TIOCSPTLCK, 0); err != nil {
		master.Close()
		return nil, nil, err
	}
	number, err := unix.IoctlGetInt(int(master.Fd()), unix.TIOCGPTN)
	if err != nil {
		master.Close()
		return nil, nil, err
	}
	slave, err := os.OpenFile(fmt.Sprintf("/dev/pts/%d", number), os.O_RDWR|syscall.O_NOCTTY, 0)
	if err != nil {
		master.Close()
		return nil, nil, err
	}
	return master, slave, nil
}

func (p *process) disposeWrites() {
	if p.stdin == nil {
		return
	}
	p.writeMu.Lock()
	p.server.writeCount.Add(-int64(len(p.writes)))
	p.writes = nil
	p.closeStdinQueueLocked()
	p.writeMu.Unlock()
	_ = p.stdin.Close()
	<-p.stdinDone
}

func (p *process) signalStdinChangeLocked() {
	close(p.stdinChanged)
	p.stdinChanged = make(chan struct{})
}

func (p *process) closeStdinQueueLocked() {
	if p.stdinClosed {
		return
	}
	p.stdinClosed = true
	pendingBytes := 0
	for _, data := range p.stdinQueue {
		pendingBytes += len(data)
	}
	p.stdinBytes -= pendingBytes
	p.server.stdinBytes.Add(-int64(pendingBytes))
	p.stdinQueue = nil
	p.signalStdinChangeLocked()
}

// writeStdin is owned by the process. An attachment can disappear after
// admission while this worker is blocked in the kernel delivering its input.
func (p *process) writeStdin() {
	defer close(p.stdinDone)
	for {
		p.writeMu.Lock()
		if p.stdinClosed {
			p.writeMu.Unlock()
			return
		}
		if len(p.stdinQueue) == 0 {
			if p.stdinEOF {
				p.closeStdinQueueLocked()
				p.writeMu.Unlock()
				_ = p.stdin.Close()
				return
			}
			changed := p.stdinChanged
			p.writeMu.Unlock()
			<-changed
			continue
		}
		data := p.stdinQueue[0]
		p.stdinQueue[0] = nil
		p.stdinQueue = p.stdinQueue[1:]
		p.signalStdinChangeLocked()
		p.writeMu.Unlock()

		_, err := p.stdin.Write(data)

		p.writeMu.Lock()
		p.stdinBytes -= len(data)
		p.server.stdinBytes.Add(-int64(len(data)))
		if err != nil {
			p.closeStdinQueueLocked()
		} else {
			p.signalStdinChangeLocked()
		}
		p.writeMu.Unlock()
	}
}

func (p *process) notify() {
	close(p.changed)
	p.changed = make(chan struct{})
	if p.session != nil {
		p.session.signalChange()
	}
}

func (p *process) readPipe(stream string, r io.Reader, wg *sync.WaitGroup) {
	defer wg.Done()
	limits := p.server.limits
	b := make([]byte, min(16384, int(limits.GetMaxOutputBytesPerProcess()), int(limits.GetMaxOutputBytes()), int(limits.GetMaxReadBytes())))
	for {
		n, err := r.Read(b)
		if n > 0 {
			p.mu.Lock()
			if p.outputDisabled {
				p.mu.Unlock()
				continue
			}
			evict := func() bool {
				if len(p.chunks) == 0 {
					return false
				}
				size := len(p.chunks[0].Data)
				p.chunks[0] = Chunk{}
				p.chunks = p.chunks[1:]
				p.outputOffset += uint64(size)
				p.bytes -= size
				p.server.outputBytes.Add(-int64(size))
				return true
			}
			for p.bytes > int(limits.GetMaxOutputBytesPerProcess())-n && evict() {
			}
			reserved := false
			for {
				total := p.server.outputBytes.Load()
				if int64(n) > int64(limits.GetMaxOutputBytes())-total {
					if evict() {
						continue
					}
					break
				}
				if p.server.outputBytes.CompareAndSwap(total, total+int64(n)) {
					reserved = true
					break
				}
			}
			if !reserved {
				msg := "global process output buffer exhausted"
				p.failure = &msg
				p.notify()
				p.mu.Unlock()
				continue
			}
			data := append([]byte(nil), b[:n]...)
			p.chunks = append(p.chunks, Chunk{Seq: p.next, Stream: stream, Data: data})
			p.next++
			p.bytes += len(data)

			p.notify()
			p.mu.Unlock()
		}
		if err != nil {
			return
		}
	}
}

func (s *Session) Read(ctx context.Context, id string, after *uint64, maxBytes int, wait time.Duration) (ReadResult, error) {
	p, err := s.get(id)
	if err != nil {
		return ReadResult{}, err
	}
	if maxBytes <= 0 || maxBytes > int(s.server.limits.GetMaxReadBytes()) {
		maxBytes = int(s.server.limits.GetMaxReadBytes())
	}
	if wait < 0 {
		wait = 0
	}
	timer := time.NewTimer(wait)
	defer timer.Stop()
	for {
		p.mu.Lock()
		result := ReadResult{Chunks: []Chunk{}, Exited: p.exited, Closed: p.closed, ExitCode: p.exitCode, Failure: p.failure, ExitSeq: p.exitSeq, ClosedSeq: p.closedSeq, NextSeq: p.next}
		size := 0
		for _, c := range p.chunks {
			if after != nil && c.Seq <= *after {
				continue
			}
			if size > 0 && len(c.Data) > maxBytes-size {
				break
			}
			data := append([]byte(nil), c.Data...)
			result.Chunks = append(result.Chunks, Chunk{Seq: c.Seq, Stream: c.Stream, Data: data})
			size += len(data)
			result.NextSeq = c.Seq + 1
		}

		ch := p.changed
		p.mu.Unlock()
		hasNewExit := result.ExitSeq != nil && (after == nil || *result.ExitSeq > *after)
		if len(result.Chunks) > 0 || result.Closed || hasNewExit || result.Failure != nil || wait == 0 {
			return result, nil
		}
		select {
		case <-ch:
		case <-timer.C:
			return result, nil
		case <-ctx.Done():
			return ReadResult{}, ctx.Err()
		}
	}
}

// WriteContext accepts stdin into a bounded process-owned queue. A retry with
// the same ID acknowledges a prior admission without delivering its data again.
func (s *Session) WriteContext(ctx context.Context, id, writeID string, data []byte) (string, error) {
	return s.writeContext(ctx, id, writeID, data, false)
}

func (s *Session) writeContext(ctx context.Context, id, writeID string, data []byte, eof bool) (string, error) {
	if writeID == "" || len(writeID) > 256 {
		return "", fmt.Errorf("%w: write ID must have 1 to 256 bytes", ErrInvalidRequest)
	}
	p, err := s.get(id)
	if err != nil {
		return "unknownProcess", nil
	}
	if p.stdin == nil {
		return "stdinClosed", nil
	}
	for {
		p.writeMu.Lock()
		if _, ok := p.writes[writeID]; ok {
			p.writeMu.Unlock()
			return "accepted", nil
		}
		if p.stdinClosed || p.stdinEOF {
			p.writeMu.Unlock()
			return "stdinClosed", nil
		}
		if err := ctx.Err(); err != nil {
			p.writeMu.Unlock()
			return "", err
		}
		limits := p.server.limits
		if len(p.writes) >= int(limits.GetMaxWritesPerProcess()) {
			p.writeMu.Unlock()
			return "", errors.New("write limit reached")
		}
		if len(data) > int(limits.GetMaxStdinQueueBytesPerProcess()) || len(data) > int(limits.GetMaxStdinQueueBytes()) {
			p.writeMu.Unlock()
			return "", fmt.Errorf("%w: stdin write exceeds queue byte limit", ErrInvalidRequest)
		}
		if len(p.stdinQueue) < int(limits.GetMaxStdinQueueChunksPerProcess()) && len(data) <= int(limits.GetMaxStdinQueueBytesPerProcess())-p.stdinBytes {
			err := p.enqueueStdinLocked(writeID, data)
			if err == nil && eof {
				p.stdinEOF = true
			}
			p.writeMu.Unlock()
			if err != nil {
				return "", err
			}
			return "accepted", nil
		}
		changed := p.stdinChanged
		p.writeMu.Unlock()
		select {
		case <-changed:
		case <-ctx.Done():
			return "", ctx.Err()
		}
	}
}

// enqueueStdinLocked records admission and queues the data as one operation.
func (p *process) enqueueStdinLocked(writeID string, data []byte) error {
	limits := p.server.limits
	for {
		n := p.server.writeCount.Load()
		if n >= int64(limits.GetMaxWrites()) {
			return errors.New("global write ID limit reached")
		}
		if p.server.writeCount.CompareAndSwap(n, n+1) {
			break
		}
	}
	for {
		n := p.server.stdinBytes.Load()
		if int64(len(data)) > int64(limits.GetMaxStdinQueueBytes())-n {
			p.server.writeCount.Add(-1)
			return errors.New("global stdin queue byte limit reached")
		}
		if p.server.stdinBytes.CompareAndSwap(n, n+int64(len(data))) {
			break
		}
	}
	p.writes[writeID] = struct{}{}
	p.stdinQueue = append(p.stdinQueue, append([]byte(nil), data...))
	p.stdinBytes += len(data)
	p.signalStdinChangeLocked()
	return nil
}
