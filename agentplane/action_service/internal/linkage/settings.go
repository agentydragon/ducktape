package linkage

import (
	"fmt"
	"maps"
	"net/url"
	"slices"
	"strings"

	"github.com/agentydragon/ducktape/agentplane/action_service/actionconfig"
)

// Validate checks what config.proto can't state of the linkage settings: each server's URL is http(s), and the shared
// Client ID Metadata Document's URL is canonical. Its errors name keys, never values.
func Validate(servers map[string]*actionconfig.McpServer, metadata *actionconfig.McpClientMetadata) error {
	for _, key := range slices.Sorted(maps.Keys(servers)) {
		if !httpURL(servers[key].GetServerUrl()) {
			return fmt.Errorf("mcp_servers.%s.server_url must be an http(s) URL", key)
		}
	}
	if metadata != nil && !canonicalDocumentURL(metadata.GetUrl()) {
		return fmt.Errorf("mcp_client_metadata.url must be the canonical HTTPS URL of %s, without a port", ClientMetadataPath)
	}
	return nil
}

func httpURL(s string) bool {
	u, err := url.Parse(s)
	return err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Host != ""
}

// canonicalDocumentURL is whether s is https://<host>/oauth/client-metadata.json written as Python's URL type writes
// it back: the client_id an authorization server fetches must be the document's own URL, byte for byte.
func canonicalDocumentURL(s string) bool {
	u, err := url.Parse(s)
	return err == nil && u.Scheme == "https" && u.User == nil && u.Host != "" && u.Port() == "" &&
		u.Host == strings.ToLower(u.Host) && u.Path == ClientMetadataPath && u.RawQuery == "" && !u.ForceQuery &&
		u.Fragment == "" && u.String() == s
}
