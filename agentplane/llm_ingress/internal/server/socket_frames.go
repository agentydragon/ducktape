package server

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
)

// WebSocket opcodes (RFC 6455 section 5.2).
const (
	opContinuation = 0x0
	opText         = 0x1
	opBinary       = 0x2
	opClose        = 0x8
	opPing         = 0x9
	opPong         = 0xA
)

// clientMessages reads the client's half of a relayed WebSocket. It holds each data message's frames until
// the message is whole and check accepts it, then forwards them unchanged. Control frames pass at once,
// which RFC 6455 allows between a message's fragments. The handshake offers no extension, so a frame with
// a reserved bit set is refused.
type clientMessages struct {
	limit int64
	check func(text bool, message []byte) error
	// pending holds bytes not yet parsed into a whole frame.
	pending []byte
	// held is the raw frames of the message being read, and message their unmasked payload.
	held    []byte
	message []byte
	open    bool
	text    bool
}

// feed parses the client's next bytes. It returns the bytes to forward now, including on an error those
// released before it.
func (c *clientMessages) feed(p []byte) ([]byte, error) {
	c.pending = append(c.pending, p...)
	var forward []byte
	consumed := 0
	defer func() {
		// Only a consumed frame moves the rest; a large frame arriving in pieces is never copied again.
		if consumed > 0 {
			c.pending = append([]byte(nil), c.pending[consumed:]...)
		}
	}()
	for {
		buf := c.pending[consumed:]
		header, size, err := parseClientFrame(buf)
		if err != nil {
			return forward, err
		}
		if header.data() && header.length > c.limit-int64(len(c.message)) {
			return forward, fmt.Errorf("a WebSocket message is over %d bytes", c.limit)
		}
		if size < 0 {
			return forward, nil
		}
		frame := buf[:size]
		if !header.data() {
			forward = append(forward, frame...)
			consumed += size
			continue
		}
		if (header.opcode == opContinuation) != c.open {
			return forward, errors.New("a WebSocket data frame interrupts or continues no message")
		}
		if !c.open {
			c.open, c.text = true, header.opcode == opText
		}
		c.held = append(c.held, frame...)
		for i, b := range frame[size-int(header.length):] {
			c.message = append(c.message, b^header.mask[i%4])
		}
		consumed += size
		if header.fin {
			if err := c.check(c.text, c.message); err != nil {
				return forward, err
			}
			forward = append(forward, c.held...)
			c.held, c.message, c.open = nil, nil, false
		}
	}
}

// unsent is every byte fed and not yet forwarded, in order.
func (c *clientMessages) unsent() []byte {
	return append(append([]byte(nil), c.held...), c.pending...)
}

type frameHeader struct {
	fin    bool
	opcode byte
	mask   [4]byte
	length int64
}

// data reports a text, binary or continuation frame; every other opcode parseClientFrame accepts is control.
func (h frameHeader) data() bool { return h.opcode < opClose }

// parseClientFrame reads one masked client frame from the start of buf. size is the whole frame's length,
// or -1 while buf holds only part of it; the header is complete once its length is known.
func parseClientFrame(buf []byte) (frameHeader, int, error) {
	var header frameHeader
	if len(buf) < 2 {
		return header, -1, nil
	}
	header.fin = buf[0]&0x80 != 0
	header.opcode = buf[0] & 0x0F
	switch header.opcode {
	case opContinuation, opText, opBinary, opClose, opPing, opPong:
	default:
		return header, 0, fmt.Errorf("unknown WebSocket opcode %#x", header.opcode)
	}
	if buf[0]&0x70 != 0 {
		return header, 0, errors.New("a WebSocket frame sets a reserved bit, but no extension was negotiated")
	}
	if buf[1]&0x80 == 0 {
		return header, 0, errors.New("a client WebSocket frame is unmasked")
	}
	offset := 2
	switch length := buf[1] & 0x7F; length {
	case 126:
		if len(buf) < offset+2 {
			return header, -1, nil
		}
		header.length = int64(binary.BigEndian.Uint16(buf[offset:]))
		offset += 2
	case 127:
		if len(buf) < offset+8 {
			return header, -1, nil
		}
		length := binary.BigEndian.Uint64(buf[offset:])
		if length > 1<<62 {
			return header, 0, errors.New("a WebSocket frame length is out of range")
		}
		header.length = int64(length)
		offset += 8
	default:
		header.length = int64(length)
	}
	if header.opcode >= opClose && (!header.fin || header.length > 125) {
		return header, 0, errors.New("a WebSocket control frame is fragmented or over 125 bytes")
	}
	if len(buf) < offset+4 {
		return header, -1, nil
	}
	copy(header.mask[:], buf[offset:])
	offset += 4
	if int64(len(buf)-offset) < header.length {
		return header, -1, nil
	}
	return header, offset + int(header.length), nil
}

// checkedSocket is a relayed WebSocket's LiteLLM end. ReverseProxy copies the client's bytes into it, and
// they pass on only as messages the route grants accept. Observing, a frame the ingress cannot read stops
// the inspection and the rest of the socket passes unchanged.
type checkedSocket struct {
	io.ReadWriteCloser
	messages *clientMessages
	observe  bool
	onError  func(error)
	// passthrough is set once observation stops.
	passthrough bool
}

func (s *checkedSocket) Write(p []byte) (int, error) {
	if s.passthrough {
		return s.ReadWriteCloser.Write(p)
	}
	forward, refused := s.messages.feed(p)
	if refused != nil {
		s.onError(refused)
		if s.observe {
			s.passthrough = true
			forward = append(forward, s.messages.unsent()...)
		}
	}
	if _, err := s.ReadWriteCloser.Write(forward); err != nil {
		return 0, err
	}
	if refused != nil && !s.observe {
		return 0, refused
	}
	return len(p), nil
}
