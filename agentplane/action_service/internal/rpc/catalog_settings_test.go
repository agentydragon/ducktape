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
	return catalog.New(settings.GetActionGroups(), nil, time.Second)
}

func newCatalog(t *testing.T, document string) *catalog.Catalog {
	t.Helper()
	groups, err := parseCatalog(document)
	if err != nil {
		t.Fatal(err)
	}
	return groups
}
