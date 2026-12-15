// Package embed exposes the inference handler for another Agentplane process to host. Its
// implementation remains in the ingress package used by the standalone server.
package embed

import ingress "github.com/agentydragon/ducktape/agentplane/llm_ingress/internal/server"

type Service = ingress.EmbeddedService

func LoadIfConfigured() (*Service, error) {
	return ingress.LoadEmbeddedIfConfigured()
}
