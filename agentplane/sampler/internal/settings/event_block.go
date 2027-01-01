package settings

import (
	"github.com/agentydragon/ducktape/agentplane/history_service/eventblockconfig"
	"github.com/agentydragon/ducktape/agentplane/journal/eventblock"
)

// samplerTargetEntries replaces History's target_entries default, which the shared EventBlockProfile message carries.
const samplerTargetEntries = 128

// PackingProfile fills omitted Sampler settings with its 128-entry default.
func (s Settings) PackingProfile() eventblock.Profile {
	file := s.GetEventBlockProfile()
	profile := eventblockconfig.Profile(file)
	if file == nil || file.TargetEntries == nil {
		profile.TargetEntries = samplerTargetEntries
	}
	return profile
}
