package session

import (
	samplersettings "github.com/agentydragon/ducktape/agentplane/sampler/internal/settings"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/testsupport"
)

func fixtureSettings() samplersettings.Settings {
	return samplersettings.Settings{Settings: testsupport.Settings()}
}
