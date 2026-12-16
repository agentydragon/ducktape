package linkage

import (
	"testing"

	"github.com/agentydragon/ducktape/agentplane/action_service/actionconfig"
)

func TestValidateRefusesURLsTheSchemaCannotJudge(t *testing.T) {
	const documentURL = "https://test-actions.example/oauth/client-metadata.json"
	valid := func(serverURL, metadataURL string) error {
		return Validate(
			map[string]*actionconfig.McpServer{"test-server": {ServerUrl: new(serverURL)}},
			&actionconfig.McpClientMetadata{Url: new(metadataURL)},
		)
	}
	if err := valid("https://test-mcp.example/mcp", documentURL); err != nil {
		t.Errorf("valid URLs: %v", err)
	}
	if err := Validate(map[string]*actionconfig.McpServer{"test-server": {ServerUrl: new("http://test-mcp.example/mcp")}}, nil); err != nil {
		t.Errorf("no shared metadata: %v", err)
	}
	for name, urls := range map[string][2]string{
		"a relative server_url":                {"/mcp", documentURL},
		"a server_url of another scheme":       {"ftp://test-mcp.example/mcp", documentURL},
		"metadata at another path":             {"https://test-mcp.example/mcp", "https://test-actions.example/client.json"},
		"metadata over plain HTTP":             {"https://test-mcp.example/mcp", "http://test-actions.example/oauth/client-metadata.json"},
		"metadata with an explicit port":       {"https://test-mcp.example/mcp", "https://test-actions.example:443/oauth/client-metadata.json"},
		"metadata with an upper case host":     {"https://test-mcp.example/mcp", "https://Test-Actions.example/oauth/client-metadata.json"},
		"metadata with a query":                {"https://test-mcp.example/mcp", documentURL + "?v=1"},
		"metadata with credentials in its URL": {"https://test-mcp.example/mcp", "https://test-user@test-actions.example/oauth/client-metadata.json"},
	} {
		if err := valid(urls[0], urls[1]); err == nil {
			t.Errorf("%s is accepted", name)
		}
	}
}
