package historytesting

import (
	"testing"

	historypb "github.com/agentydragon/ducktape/agentplane/history_service/api/history/history_servicepb"
	"github.com/agentydragon/ducktape/agentplane/journal/eventblock"
)

// EventPackers uses small blocks for every concrete event kind in storage and projection tests.
func EventPackers(t testing.TB, targetEntries int) map[historypb.EventKind]*eventblock.Packer {
	t.Helper()
	packer, err := eventblock.NewPacker(eventblock.Profile{TargetBytes: 4 << 10, TargetEntries: targetEntries, Level: 1})
	if err != nil {
		t.Fatal(err)
	}
	packers := make(map[historypb.EventKind]*eventblock.Packer, len(historypb.EventKind_name)-1)
	for number := range historypb.EventKind_name {
		if number != 0 {
			packers[historypb.EventKind(number)] = packer
		}
	}
	return packers
}
