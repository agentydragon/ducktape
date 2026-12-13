package sessionstore

import (
	"bytes"
	"fmt"

	"github.com/agentydragon/ducktape/agentplane/eventblock"
)

type packingEntry struct {
	sequence       uint64
	frame          []byte
	standaloneWire []byte
}

func (entry packingEntry) packable() bool { return len(entry.frame) > 0 }

func standaloneBytes(entries []packingEntry) (int, bool) {
	total := 0
	for _, entry := range entries {
		if entry.standaloneWire == nil {
			return 0, false
		}
		total += len(entry.standaloneWire)
	}
	return total, true
}

// packJournal offers each contiguous cut to the writer, with a nil block for
// standalone rows. A gap or unpackable row closes a stream. Only live writes
// leave the last partial block open. A repack may read a block spanning its
// opening cursor, but must not combine later frames across that boundary.
func packJournal(entries []packingEntry, profile eventblock.Profile, through uint64, flushTail bool, emit func([]packingEntry, []byte) error) error {
	packer, err := eventblock.NewPacker(profile)
	if err != nil {
		return err
	}
	frames := make([][]byte, len(entries))
	for i, entry := range entries {
		frames[i] = entry.frame
	}
	for start := 0; start < len(entries); {
		if !entries[start].packable() {
			if err := emit(entries[start:start+1], nil); err != nil {
				return err
			}
			start++
			continue
		}
		end := start + 1
		for end < len(entries) && entries[end].packable() && entries[end-1].sequence < through && entries[end].sequence == entries[end-1].sequence+1 {
			end++
		}
		for start < end {
			cut := packer.Next(frames[start:end], flushTail || end < len(entries))
			var block []byte
			switch cut.Decision {
			case eventblock.NeedMore:
				return nil
			case eventblock.Standalone:
				// Keep the oversized frame in its own row.
			case eventblock.Seal:
				block, err = packer.Encode(frames[start : start+cut.N])
				if err != nil {
					return err
				}
			default:
				return fmt.Errorf("unknown event block decision %d", cut.Decision)
			}
			if err := emit(entries[start:start+cut.N], block); err != nil {
				return err
			}
			start += cut.N
		}
	}
	return nil
}

func verifyJournalBlock(payload []byte, first, last uint64, source []packingEntry) error {
	decoded, err := decodeAPBJournalBlock(payload, first, last)
	if err != nil {
		return fmt.Errorf("verify output block %d–%d: %w", first, last, err)
	}
	if len(decoded) != len(source) {
		return fmt.Errorf("output block %d–%d has %d source entries", first, last, len(source))
	}
	for i, entry := range source {
		cursor := first + uint64(i)
		if entry.sequence != cursor || !entry.packable() || !bytes.Equal(decoded[i], entry.frame) {
			return fmt.Errorf("output block %d–%d does not preserve ordered source frame %d", first, last, cursor)
		}
	}
	return nil
}
