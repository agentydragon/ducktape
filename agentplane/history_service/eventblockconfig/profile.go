package eventblockconfig

import (
	"github.com/agentydragon/ducktape/agentplane/history_service/historyconfig"
	"github.com/agentydragon/ducktape/agentplane/journal/eventblock"
)

// Profile converts the shared settings to a packing profile. A nil file uses
// the protobuf defaults. An omitted limits message uses the APB v1 ceilings.
func Profile(file *historyconfig.EventBlockProfile) eventblock.Profile {
	codec := "zstd"
	switch compression := file.GetCompression(); compression {
	case historyconfig.EventBlockCompression_EVENT_BLOCK_COMPRESSION_UNSPECIFIED, historyconfig.EventBlockCompression_EVENT_BLOCK_COMPRESSION_ZSTD:
	default:
		codec = compression.String()
	}
	return eventblock.Profile{
		ReadLimits:    limits(file.GetReadLimits()),
		WriteLimits:   limits(file.GetWriteLimits()),
		TargetBytes:   int(file.GetTargetBytes()),
		TargetEntries: int(file.GetTargetEntries()),
		Codec:         codec,
		Level:         int(file.GetLevel()),
	}
}

func limits(file *historyconfig.EventBlockLimits) eventblock.Limits {
	if file == nil {
		return eventblock.Limits{}
	}
	return eventblock.Limits{MaxBytes: int(file.GetMaxBytes()), MaxEntries: int(file.GetMaxEntries())}
}
