package rpc

import (
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/action_service/testing/settingstest"

	"github.com/agentydragon/ducktape/agentplane/action_service/internal/admission/catalog"
)

// parseCatalog builds the catalog of an `action_groups` setting, decoded as the service decodes its settings file.
func parseCatalog(document string) (*catalog.Catalog, error) {
	settings, err := settingstest.ActionGroups(document, nil)
	if err != nil {
		return nil, err
	}
	return catalog.New(settings.GetActionGroups(), nil)
}

func newCatalog(t *testing.T, document string) *catalog.Catalog {
	t.Helper()
	groups, err := parseCatalog(document)
	if err != nil {
		t.Fatal(err)
	}
	return groups
}

// offerTool simulates an executor publishing a tool after settings have been read.
func offerTool(t *testing.T, groups *catalog.Catalog, key, name, description, schema string) {
	t.Helper()
	def, err := catalog.GeneratedInput(description, name, false, []byte(schema), time.Second)
	if err != nil {
		t.Fatal(err)
	}
	def.Title, def.Annotations = nil, nil
	groups.Update(key, func(g *catalog.Group) {
		if mcp, ok := g.Executor.(catalog.MCPBinding); ok {
			def = mcp.WithPresentation(name, def)
		}
		g.Actions[name] = def
	})
}
