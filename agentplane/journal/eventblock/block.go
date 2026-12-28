// Package eventblock stores a bounded, ordered group of opaque journal frames.
package eventblock

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"sync"

	"github.com/klauspost/compress/zstd"
)

// Format v1: APB, version byte, decoded length (big-endian uint32), then
// dictionary-free zstd over a sequence of uint32-length-prefixed frames.
// Reader limits are format constants, independent of the current writer profile.
const (
	magic          = "APB\x01"
	header         = len(magic) + 4
	MaxBytes       = 8 << 20
	MaxEntries     = 256
	MaxStoredBytes = MaxBytes + (64 << 10)
)

// Limits bounds a single APB block. Zero fields use the v1 format maxima.
type Limits struct {
	MaxBytes   int
	MaxEntries int
}

func (l Limits) effective() Limits {
	if l.MaxBytes == 0 {
		l.MaxBytes = MaxBytes
	}
	if l.MaxEntries == 0 {
		l.MaxEntries = MaxEntries
	}
	return l
}

func (l Limits) valid() bool {
	return l.MaxBytes >= 4 && l.MaxBytes <= MaxBytes && l.MaxEntries >= 1 && l.MaxEntries <= MaxEntries
}

// Profile configures APB encoding in both History YAML and Sampler JSON.
type Profile struct {
	ReadLimits    Limits
	WriteLimits   Limits
	TargetBytes   int    `json:"target_bytes,omitempty"`
	TargetEntries int    `json:"target_entries,omitempty"`
	Codec         string `json:"codec,omitempty"`
	Level         int    `json:"level,omitempty"`
}

func DefaultProfile(entries int) Profile {
	return Profile{TargetBytes: 64 << 10, TargetEntries: entries, Codec: "zstd", Level: 3}
}

type Packer struct {
	profile Profile
	encoder *zstd.Encoder
}

// Profile returns the immutable writer policy used for packing.
func (p *Packer) Profile() Profile { return p.profile }

func (p Profile) Validate() error {
	read, write := p.ReadLimits.effective(), p.WriteLimits.effective()
	if !read.valid() || !write.valid() || write.MaxBytes > read.MaxBytes || write.MaxEntries > read.MaxEntries {
		return fmt.Errorf("invalid event block limits: write %+v must fit read %+v within APB v1", write, read)
	}
	if p.TargetBytes < 1 || p.TargetBytes > MaxBytes || p.TargetEntries < 1 || p.TargetEntries > MaxEntries || p.Level < 1 || p.Level > 4 {
		return fmt.Errorf("invalid event block profile: %+v", p)
	}
	if p.Codec != "" && p.Codec != "zstd" {
		return fmt.Errorf("unsupported event block codec %q", p.Codec)
	}
	return nil
}

func NewPacker(p Profile) (*Packer, error) {
	if err := p.Validate(); err != nil {
		return nil, err
	}
	w, err := zstd.NewWriter(nil, zstd.WithEncoderLevel(zstd.EncoderLevelFromZstd(p.Level)), zstd.WithEncoderConcurrency(1))
	if err != nil {
		return nil, err
	}
	return &Packer{profile: p, encoder: w}, nil
}

type Decision int

const (
	NeedMore Decision = iota
	Seal
	Standalone
)

type Cut struct {
	Decision Decision
	N        int
}

// Next plans one block within a single ordered stream. At a database page
// boundary the caller retains a NeedMore tail; at a stream boundary it flushes.
func (p *Packer) Next(frames [][]byte, flushTail bool) Cut {
	return p.next(len(frames), func(i int) int { return len(frames[i]) }, flushTail)
}

// NextSizes applies the same policy to lengths before fetching large payloads.
func (p *Packer) NextSizes(sizes []int, flushTail bool) Cut {
	return p.next(len(sizes), func(i int) int { return sizes[i] }, flushTail)
}

func (p *Packer) next(count int, length func(int) int, flushTail bool) Cut {
	size := 0
	limits := p.profile.WriteLimits.effective()
	for i := range count {
		n := length(i)
		if n < 0 || n > limits.MaxBytes-size-4 {
			if i == 0 {
				return Cut{Standalone, 1}
			}
			return Cut{Seal, i}
		}
		size += 4 + n
		if size >= p.profile.TargetBytes || i+1 >= min(p.profile.TargetEntries, limits.MaxEntries) {
			return Cut{Seal, i + 1}
		}
	}
	if flushTail && count > 0 {
		return Cut{Seal, count}
	}
	return Cut{NeedMore, 0}
}

func (p *Packer) Encode(frames [][]byte) ([]byte, error) {
	limits := p.profile.WriteLimits.effective()
	if len(frames) == 0 || len(frames) > limits.MaxEntries {
		return nil, errors.New("invalid event block entry count")
	}
	size := 0
	for _, f := range frames {
		if len(f) > limits.MaxBytes-size-4 {
			return nil, errors.New("event block exceeds format limit")
		}
		size += len(f) + 4
	}
	raw := make([]byte, 0, size)
	for _, f := range frames {
		raw = binary.BigEndian.AppendUint32(raw, uint32(len(f)))
		raw = append(raw, f...)
	}
	dst := binary.BigEndian.AppendUint32([]byte(magic), uint32(size))
	return p.encoder.EncodeAll(raw, dst), nil
}

// IsBlock recognizes the APB family, including unsupported versions.
func IsBlock(b []byte) bool { return bytes.HasPrefix(b, []byte("APB")) }

var decoder = sync.OnceValues(func() (*zstd.Decoder, error) {
	return zstd.NewReader(nil, zstd.WithDecoderConcurrency(1), zstd.WithDecoderMaxMemory(MaxBytes), zstd.WithDecodeAllCapLimit(true))
})

// ErrUnsupportedVersion identifies an APB prefix without a recognized format version.
var ErrUnsupportedVersion = errors.New("unsupported APB block version")

// Decode accepts the full v1 format for offline tools.
func Decode(b []byte) ([][]byte, error) { return Limits{}.Decode(b) }

// Decode returns views into one decoded allocation. Callers treat the views as immutable.
func (l Limits) Decode(b []byte) ([][]byte, error) {
	l = l.effective()
	if !l.valid() {
		return nil, errors.New("invalid event block read limits")
	}
	if len(b) < header || string(b[:len(magic)]) != magic || len(b) > MaxStoredBytes {
		if IsBlock(b) && !bytes.HasPrefix(b, []byte(magic)) {
			return nil, ErrUnsupportedVersion
		}
		return nil, errors.New("invalid event block header")
	}
	size := binary.BigEndian.Uint32(b[len(magic):header])
	if size < 4 || size > uint32(l.MaxBytes) {
		return nil, errors.New("invalid decoded size")
	}
	d, err := decoder()
	if err != nil {
		return nil, err
	}
	raw, err := d.DecodeAll(b[header:], make([]byte, 0, size))
	if err != nil {
		return nil, err
	}
	if len(raw) != int(size) {
		return nil, errors.New("event block size mismatch")
	}
	var frames [][]byte
	for len(raw) > 0 {
		if len(raw) < 4 || len(frames) >= l.MaxEntries {
			return nil, errors.New("invalid event block framing")
		}
		n := binary.BigEndian.Uint32(raw)
		raw = raw[4:]
		if uint64(n) > uint64(len(raw)) {
			return nil, errors.New("truncated event frame")
		}
		frames = append(frames, raw[:n:n])
		raw = raw[n:]
	}
	return frames, nil
}
