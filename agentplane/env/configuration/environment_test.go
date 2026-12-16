package configuration

import (
	"reflect"
	"testing"

	"github.com/agentydragon/ducktape/agentplane/env/envconfig"
)

func TestEnvironmentKeepsInheritanceExplicit(t *testing.T) {
	environ := map[string]string{"PATH": "/usr/bin", "OPENAI_API_KEY": "runner-secret", "TZDIR": "/image/zoneinfo", "HOME": "/image/home"}
	child := resolveVariables(&envconfig.EnvironmentVariables{Inherit: []string{"PATH", "TZDIR"}, Values: map[string]string{"TZDIR": "/deployment/zoneinfo"}}, environ)
	if want := (map[string]string{"PATH": "/usr/bin", "TZDIR": "/deployment/zoneinfo"}); !reflect.DeepEqual(child, want) {
		t.Fatalf("environment = %v, want %v", child, want)
	}
}
