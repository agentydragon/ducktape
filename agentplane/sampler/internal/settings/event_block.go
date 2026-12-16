package settings

import "github.com/agentydragon/ducktape/agentplane/eventblock"

// samplerTargetEntries replaces History's target_entries default, which the shared EventBlockProfile message carries.
const samplerTargetEntries = 128

// PackingProfile fills omitted Sampler settings with its 128-entry default.
func (s Settings) PackingProfile() eventblock.Profile {
	file := s.GetEventBlockProfile()
	entries := samplerTargetEntries
	if file != nil && file.TargetEntries != nil {
		entries = int(file.GetTargetEntries())
	}
	return eventblock.Profile{TargetBytes: int(file.GetTargetBytes()), TargetEntries: entries, Codec: file.GetCodec(), Level: int(file.GetLevel())}
}
