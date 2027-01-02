package toolcontract

import (
	"strings"

	"github.com/agentydragon/ducktape/agentplane/sampler/protocol"
)

// HostActionDefinition separates an Action's listing from its full call contract.
func HostActionDefinition(name string, tool protocol.ToolName, description string, contract protocol.CodeActionContract) protocol.CodeToolDefinition {
	description, help, _ := strings.Cut(strings.TrimSpace(description), "\n\n")
	contract.Help = strings.TrimSpace(help)
	return protocol.CodeToolDefinition{
		Name: normalizeCodeModeIdentifier(name), ToolName: tool, Description: description,
		Kind: "function", Action: &contract,
	}
}
