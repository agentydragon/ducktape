package server

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/app/appconfig"
	apphttp "github.com/agentydragon/ducktape/agentplane/app/internal/httpapi"
	"github.com/agentydragon/ducktape/agentplane/app/internal/server/testauth"
	"github.com/agentydragon/ducktape/agentplane/app/internal/settings"
	"github.com/agentydragon/ducktape/agentplane/app/publicconfig"
	policypb "github.com/agentydragon/ducktape/agentplane/policy/v1"
	sessionpb "github.com/agentydragon/ducktape/agentplane/proto/session"
	"github.com/agentydragon/ducktape/agentplane/sandboxes/runtimeconfig"
	"github.com/agentydragon/ducktape/agentplane/sandboxes/runtimeconfig/catalogconfig"
	"google.golang.org/grpc"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/durationpb"
)

func TestAppConfigRoutesUseGeneratedProtoJSONAndCallerAuthentication(t *testing.T) {
	fixture := testauth.New(t)
	authentication := fixture.Auth

	// Nil slices (HARNESS_CLAUDE models, the preset's PolicySets) must reach the browser as [], not null.
	config := settings.Config{
		Models: runtimeconfig.ModelCatalog{
			Harnesses: map[string][]string{
				"HARNESS_CODEX":  {"model-a"},
				"HARNESS_CLAUDE": nil,
			},
		},
		Settings: &appconfig.Settings{
			Models: &catalogconfig.ModelCatalog{RouteGroups: []*catalogconfig.RouteGroup{{
				Id: proto.String("local"), DisplayName: proto.String("Local"), Models: []string{"model-a"},
			}}, Models: []*catalogconfig.ModelOption{{
				Model: proto.String("model-a"), DisplayName: proto.String("Model A"), ReasoningEfforts: []string{"low", "high"},
				DefaultReasoningEffort: proto.String("high"),
			}}},
			FrontendConfig: &publicconfig.FrontendConfig{
				TraceSearch: &publicconfig.TraceSearch{
					GrafanaBaseUrl: proto.String("https://grafana.example.test/"), TempoDatasourceUid: proto.String("fixture-tempo"),
					DeploymentEnvironment: proto.String("fixture"),
				},
				LangfuseSearch: &publicconfig.LangfuseSearch{
					BaseUrl: proto.String("https://langfuse.example.test/"), ProjectId: proto.String("fixture-project"),
					SessionMetadataKey: proto.String("session"), SandboxIdentityMetadataKey: proto.String("identity"),
					SandboxIdentityUidMetadataKey: proto.String("identity_uid"),
				},
				Headlamp: &publicconfig.Headlamp{BaseUrl: proto.String("https://headlamp.example.test/"), ClusterName: proto.String("fixture")},
			},
			ThreadPresets: map[string]*publicconfig.ThreadPreset{
				"default": {
					Harness: sessionpb.Harness_HARNESS_CODEX.Enum(), Model: proto.String("model-a"), Cwd: proto.String("/workspace"),
					Instructions: proto.String(""), SetupScript: proto.String(""),
				},
			},
			SandboxPresetList: []*publicconfig.SandboxPreset{
				{
					Name: proto.String("work"), Title: proto.String("Work"), Template: proto.String("linux"), InboxTags: []string{"team"},
					ThreadPreset: proto.String("default"),
				},
			},
			NewSandboxDefaults: &publicconfig.NewSandboxDefaults{WakeOnSend: proto.Bool(true), IdleSuspendAfter: durationpb.New(15 * time.Minute)},
		},
	}
	server := newHTTPServer(authentication)
	policySets := &appConfigPolicySetNames{names: []string{"alpha", "zeta"}}
	if err := apphttp.NewAppConfigHandler(config, policySets).RegisterRoutes(server); err != nil {
		t.Fatal(err)
	}
	handler := server.Handler(authentication)

	for _, path := range []string{
		"/upstream/app-config/v1/models",
		"/upstream/app-config/v1/presets",
		"/upstream/app-config/v1/frontend-config",
		"/upstream/app-config/v1/sandbox-form",
	} {
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, httptest.NewRequest(http.MethodGet, path, nil))
		if response.Code != http.StatusUnauthorized {
			t.Errorf("unauthenticated GET %s status = %d, want 401; body: %s", path, response.Code, response.Body.String())
		}
	}

	for _, test := range []struct {
		path string
		want string
	}{
		{
			path: "/upstream/app-config/v1/models",
			want: `{"models":[{"model":"model-a","displayName":"Model A · Local","reasoningEfforts":["low","high"],"defaultReasoningEffort":"high"}],"harnesses":[{"harness":"HARNESS_CLAUDE","models":[]},{"harness":"HARNESS_CODEX","models":["model-a"]}]}`,
		},
		{
			path: "/upstream/app-config/v1/models?include_route_groups=true",
			want: `{"grouping":{"groups":[{"id":"local","displayName":"Local","models":["model-a"]}]},"models":[{"model":"model-a","displayName":"Model A","reasoningEfforts":["low","high"],"defaultReasoningEffort":"high"}],"harnesses":[{"harness":"HARNESS_CLAUDE","models":[]},{"harness":"HARNESS_CODEX","models":["model-a"]}]}`,
		},
		{
			path: "/upstream/app-config/v1/presets",
			want: `{"presets":[{"name":"work","title":"Work","template":"linux","policySets":[],"inboxTags":["team"],"threadPreset":"default","bootstrap":null}],"threadPresets":{"default":{"title":null,"harness":"HARNESS_CODEX","model":"model-a","cwd":"/workspace","reasoningEffort":null,"instructions":"","setupScript":""}}}`,
		},
		{
			path: "/upstream/app-config/v1/frontend-config",
			want: `{"frontendConfig":{"traceSearch":{"grafanaBaseUrl":"https://grafana.example.test/","tempoDatasourceUid":"fixture-tempo","deploymentEnvironment":"fixture"},"langfuseSearch":{"baseUrl":"https://langfuse.example.test/","projectId":"fixture-project","sessionMetadataKey":"session","sandboxIdentityMetadataKey":"identity","sandboxIdentityUidMetadataKey":"identity_uid"},"headlamp":{"baseUrl":"https://headlamp.example.test/","clusterName":"fixture"}}}`,
		},
		{
			path: "/upstream/app-config/v1/sandbox-form",
			want: `{"policySets":["alpha","zeta"],"newSandboxDefaults":{"wakeOnSend":true,"idleSuspendAfter":"900s"}}`,
		},
	} {
		request := httptest.NewRequest(http.MethodGet, test.path, nil)
		fixture.Authorize(request)
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, request)
		if response.Code != http.StatusOK {
			t.Fatalf("GET %s status = %d, want 200; body: %s", test.path, response.Code, response.Body.String())
		}
		var got, want any
		if err := json.Unmarshal(response.Body.Bytes(), &got); err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal([]byte(test.want), &want); err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("GET %s body = %v, want %v", test.path, got, want)
		}
	}
	if policySets.calls != 1 {
		t.Fatalf("PolicyService name-list calls = %d, want one per form request", policySets.calls)
	}
}

type appConfigPolicySetNames struct {
	calls int
	names []string
	err   error
}

func (r *appConfigPolicySetNames) ListPolicySetNames(context.Context, *policypb.ListPolicySetNamesRequest, ...grpc.CallOption) (*policypb.ListPolicySetNamesResponse, error) {
	r.calls++
	if r.err != nil {
		return nil, r.err
	}
	return &policypb.ListPolicySetNamesResponse{Names: r.names}, nil
}

func TestSandboxFormReturnsUnavailableWhenPolicyServiceFails(t *testing.T) {
	fixture := testauth.New(t)
	authentication := fixture.Auth
	server := newHTTPServer(authentication)
	policySets := &appConfigPolicySetNames{err: errors.New("policy backend unavailable")}
	if err := apphttp.NewAppConfigHandler(settings.Config{}, policySets).RegisterRoutes(server); err != nil {
		t.Fatal(err)
	}
	request := httptest.NewRequest(http.MethodGet, "/upstream/app-config/v1/sandbox-form", nil)
	fixture.Authorize(request)
	response := httptest.NewRecorder()
	server.Handler(authentication).ServeHTTP(response, request)
	if response.Code != http.StatusServiceUnavailable {
		t.Fatalf("GET sandbox form status = %d, want 503; body: %s", response.Code, response.Body.String())
	}
}
