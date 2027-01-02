package main

import (
	"testing"

	"github.com/agentydragon/ducktape/agentplane/action_service/internal/admission/catalog"
	"github.com/agentydragon/ducktape/agentplane/action_service/testing/settingstest"
)

func newCatalog(t *testing.T, document string) *catalog.Catalog {
	t.Helper()
	settings, err := settingstest.ActionGroups(document, nil)
	if err != nil {
		t.Fatal(err)
	}
	groups, err := catalog.New(settings.GetActionGroups(), nil)
	if err != nil {
		t.Fatal(err)
	}
	return groups
}
