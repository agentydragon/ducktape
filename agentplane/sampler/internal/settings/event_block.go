package settings

import (
	"github.com/agentydragon/ducktape/agentplane/eventblock"
	"github.com/agentydragon/ducktape/agentplane/history_service/historyconfig"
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

// eventBlockCodec reads compression, else the deprecated codec string.
// CLEANUP(added 2026-12-17): read compression alone once codec is reserved.
func eventBlockCodec(file *historyconfig.EventBlockProfile) string {
	if file.GetCompression() == historyconfig.EventBlockCompression_EVENT_BLOCK_COMPRESSION_ZSTD {
		return "zstd"
	}
	return file.GetCodec()
}
