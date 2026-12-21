package server

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	apppb "github.com/agentydragon/ducktape/agentplane/app/appservicepb"

	"github.com/agentydragon/ducktape/agentplane/app/internal/journalcache"

	apphttp "github.com/agentydragon/ducktape/agentplane/app/internal/httpapi"
	"github.com/agentydragon/ducktape/agentplane/app/internal/server/testauth"
	"github.com/agentydragon/ducktape/agentplane/app/internal/status"
)

func TestSystemStatusUsesGeneratedProtoJSONAndCallerAuthentication(t *testing.T) {
	checker, err := status.New([]status.Probe{
		{Name: "healthy", Check: func(context.Context) error { return nil }},
		{Name: "down", Check: func(context.Context) error { return errors.New("fixture unavailable") }},
	}, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	fixture := testauth.New(t)
	authentication := fixture.Auth
	server := newHTTPServer(authentication)
	if err := apphttp.NewSystemStatusHandler(checker, new(journalcache.Cache)).RegisterRoutes(server); err != nil {
		t.Fatal(err)
	}
	handler := server.Handler(authentication)

	request := httptest.NewRequest(http.MethodPost, "/upstream/app"+apppb.AppService_GetSystemStatus_FullMethodName, strings.NewReader(`{}`))
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated system status = %d: %s", response.Code, response.Body.String())
	}

	request = httptest.NewRequest(http.MethodPost, "/upstream/app"+apppb.AppService_GetSystemStatus_FullMethodName, strings.NewReader(`{}`))
	fixture.Authorize(request)
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Connect-Protocol-Version", "1")
	response = httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusOK {
		t.Fatalf("system status = %d: %s", response.Code, response.Body.String())
	}
	var body struct {
		Components []struct {
			Name      string  `json:"name"`
			State     string  `json:"state"`
			Detail    *string `json:"detail"`
			CheckedAt string  `json:"checkedAt"`
		} `json:"components"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if len(body.Components) != 2 {
		t.Fatalf("components = %+v, want healthy and down checks; body: %s", body.Components, response.Body.String())
	}
	if got := body.Components[0]; got.Name != "healthy" || got.State != "SYSTEM_COMPONENT_STATE_OK" || got.Detail != nil {
		t.Errorf("healthy component = %+v", got)
	}
	if got := body.Components[1]; got.Name != "down" || got.State != "SYSTEM_COMPONENT_STATE_DOWN" || got.Detail == nil || !strings.Contains(*got.Detail, "fixture unavailable") {
		t.Errorf("down component = %+v", got)
	}
	for _, component := range body.Components {
		if _, err := time.Parse(time.RFC3339Nano, component.CheckedAt); err != nil {
			t.Errorf("checkedAt %q is not ProtoJSON timestamp: %v", component.CheckedAt, err)
		}
	}
}
