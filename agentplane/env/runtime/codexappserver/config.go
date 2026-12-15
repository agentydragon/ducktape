package codexappserver

import "github.com/agentydragon/ducktape/agentplane/env/runtime/internal/harnesses/codex"

// ValidateConfig checks the operator's extra Codex config keys, so a bad one fails Runtime startup instead of
// the shared app-server's launch.
func ValidateConfig(config map[string]any) error { return codex.ValidateConfig(config) }
