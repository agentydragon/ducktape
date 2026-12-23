package eventcodec

import (
	"bytes"
	"compress/gzip"
	"io"

	"github.com/agentydragon/ducktape/agentplane/journal/eventblock"
	eventlogpb "github.com/agentydragon/ducktape/agentplane/proto/event_log"
	"google.golang.org/protobuf/proto"
)

const (
	GzipThreshold = 4096
	GzipHeader    = "\x1f\x8b"
)

// Historical journal bytes also exist in History, whose duplicate checks compare
// exact records. Compress individual physical rows without rewriting events.
// A gzip header cannot begin a valid protobuf message (wire type 7 is invalid).
func Encode(wire []byte) ([]byte, error) {
	if len(wire) < GzipThreshold {
		return wire, nil
	}
	var compressed bytes.Buffer
	writer, err := gzip.NewWriterLevel(&compressed, gzip.BestSpeed)
	if err != nil {
		return nil, err
	}
	if _, err := writer.Write(wire); err != nil {
		return nil, err
	}
	if err := writer.Close(); err != nil {
		return nil, err
	}
	if compressed.Len() >= len(wire) {
		return wire, nil
	}
	return compressed.Bytes(), nil
}

func Decode(wire []byte, entry *eventlogpb.EventEntry) error {
	wire, err := Uncompress(wire)
	if err != nil {
		return err
	}
	return proto.Unmarshal(wire, entry)
}

func Uncompress(wire []byte) ([]byte, error) {
	return unpack(wire, 0)
}

// UnpackPackableEntry bounds standalone decompression to the shared event block format.
// A nil frame means the original row is valid standalone storage but too large to pack.
func UnpackPackableEntry(wire []byte) ([]byte, error) {
	return unpack(wire, eventblock.MaxBytes-4)
}

func IsGzip(wire []byte) bool {
	return bytes.HasPrefix(wire, []byte(GzipHeader))
}

func unpack(wire []byte, limit int) ([]byte, error) {
	if IsGzip(wire) {
		reader, err := gzip.NewReader(bytes.NewReader(wire))
		if err != nil {
			return nil, err
		}
		defer reader.Close()
		var input io.Reader = reader
		if limit > 0 {
			input = io.LimitReader(input, int64(limit)+1)
		}
		decoded, err := io.ReadAll(input)
		if err != nil {
			return nil, err
		}
		wire = decoded
	}
	if limit > 0 && len(wire) > limit {
		return nil, nil
	}
	return wire, nil
}
