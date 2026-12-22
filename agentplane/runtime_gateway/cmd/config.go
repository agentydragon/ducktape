package main

import (
	"fmt"
	"os"
	"strings"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/environmentsconfig"
	"github.com/agentydragon/ducktape/agentplane/protosettings"
)

const configFileEnv = "AGENTPLANE_RUNTIME_GATEWAY_CONFIG_FILE"

type config struct {
	settings *environmentsconfig.RuntimeGatewaySettings
}

func loadConfig() (config, error) {
	path := os.Getenv(configFileEnv)
	if strings.TrimSpace(path) == "" {
		return config{}, fmt.Errorf("%s is required", configFileEnv)
	}
	var settings environmentsconfig.RuntimeGatewaySettings
	if err := protosettings.Load(path, &settings); err != nil {
		return config{}, fmt.Errorf("decode Runtime gateway settings: %w", err)
	}
	return config{settings: &settings}, nil
}
