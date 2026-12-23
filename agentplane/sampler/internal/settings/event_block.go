package settings

import (
	"github.com/agentydragon/ducktape/agentplane/history_service/historyconfig"
	"github.com/agentydragon/ducktape/agentplane/journal/eventblock"
)

// samplerTargetEntries replaces History's target_entries default, which the shared EventBlockProfile message carries.
const samplerTargetEntries = 128

// PackingProfile fills omitted Sampler settings with its 128-entry default.
func (s Settings) PackingProfile() eventblock.Profile {
	file := s.GetEventBlockProfile()
	entries := samplerTargetEntries
	if file != nil && file.TargetEntries != nil {
		entries = int(file.GetTargetEntries())
	}
	return eventblock.Profile{TargetBytes: int(file.GetTargetBytes()), TargetEntries: entries, Codec: eventBlockCodec(file), Level: int(file.GetLevel())}
}

// eventBlockCodec names the eventblock codec for compression; absent means zstd.
func eventBlockCodec(file *historyconfig.EventBlockProfile) string {
	switch compression := file.GetCompression(); compression {
	case historyconfig.EventBlockCompression_EVENT_BLOCK_COMPRESSION_UNSPECIFIED, historyconfig.EventBlockCompression_EVENT_BLOCK_COMPRESSION_ZSTD:
		return "zstd"
	default:
		return compression.String()
	}
}
