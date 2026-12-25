package storage

import (
	"slices"
	"testing"

	"github.com/agentydragon/ducktape/agentplane/journal/eventblock"
)

func TestBlockBatchesBoundBufferedBytes(t *testing.T) {
	for _, test := range []struct {
		name        string
		storedBytes int
		blocks      int
		wantBatches int
	}{
		{name: "small blocks share one read", storedBytes: 2 << 10, blocks: 300, wantBatches: 1},
		{name: "full blocks split", storedBytes: eventblock.MaxStoredBytes, blocks: 2*blockReadBatch + 1, wantBatches: 3},
	} {
		t.Run(test.name, func(t *testing.T) {
			blocks := map[uint64]int{}
			var want []int64
			for i := range test.blocks {
				first := uint64(1000 - 3*i)
				blocks[first] = test.storedBytes
				want = append(want, int64(first))
			}
			slices.Sort(want)
			batches := blockBatches(blocks)
			if len(batches) != test.wantBatches {
				t.Fatalf("got %d batches, want %d", len(batches), test.wantBatches)
			}
			for _, batch := range batches {
				if bytes := len(batch) * test.storedBytes; bytes > blockReadBytes {
					t.Errorf("batch of %d blocks buffers %d bytes, over %d", len(batch), bytes, blockReadBytes)
				}
			}
			if got := slices.Concat(batches...); !slices.Equal(got, want) {
				t.Errorf("batches read %v, want each block once in cursor order %v", got, want)
			}
		})
	}
}
