package server

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	appb "github.com/agentydragon/ducktape/agentplane/app/api/appservicepb"
	"github.com/agentydragon/ducktape/agentplane/app/appconfig"
	apphttp "github.com/agentydragon/ducktape/agentplane/app/internal/httpapi"
	"github.com/agentydragon/ducktape/agentplane/app/internal/server/testauth"
	"github.com/agentydragon/ducktape/agentplane/app/internal/settings"
	"github.com/agentydragon/ducktape/agentplane/app/publicconfig"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/api/environmentpb"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/runtimeconfig"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/runtimeconfig/catalogconfig"
	"github.com/agentydragon/ducktape/agentplane/policy/api/policypb"
	sessionpb "github.com/agentydragon/ducktape/agentplane/proto/session"
	"google.golang.org/grpc"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/durationpb"
)

func TestAppConfigConnectRoutesUseProtoJSONAndCallerAuthentication(t *testing.T) {
	fixture := testauth.New(t)
	authentication := fixture.Auth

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
				AuthoredThreads: proto.Bool(true),
				TraceSearch: &publicconfig.TraceSearch{
					GrafanaBaseUrl: proto.String("https://grafana.example.test/"), TempoDatasourceUid: proto.String("fixture-tempo"),
					DeploymentEnvironment: proto.String("fixture"),
				},
				LangfuseSearch: &publicconfig.LangfuseSearch{
					BaseUrl: proto.String("https://langfuse.example.test/"), ProjectId: proto.String("fixture-project"),
					SessionMetadataKey: proto.String("session"), EnvironmentIdentityMetadataKey: proto.String("identity"),
					EnvironmentIdentityUidMetadataKey: proto.String("identity_uid"),
				},
				Headlamp: &publicconfig.Headlamp{BaseUrl: proto.String("https://headlamp.example.test/"), ClusterName: proto.String("fixture")},
			},
			SessionPresets: map[string]*publicconfig.SessionPreset{
				"default": {
					Harness: sessionpb.Harness_HARNESS_CODEX.Enum(), Model: proto.String("model-a"), Cwd: proto.String("/workspace"),
					Instructions: proto.String(""), SetupScript: proto.String(""),
				},
			},
			EnvironmentPresetList: []*publicconfig.EnvironmentPreset{
				{
					Name: proto.String("work"), SessionPreset: proto.String("default"),
					Identity: &publicconfig.EnvironmentPreset_NewIdentity{NewIdentity: &publicconfig.EnvironmentPreset_IdentityToCreate{PolicySets: []string{"team"}}},
					Backend:  &publicconfig.EnvironmentPreset_KubernetesVm{KubernetesVm: &environmentpb.KubernetesVm{}},
				},
			},
			NewEnvironmentDefaults: &publicconfig.NewEnvironmentDefaults{WakeOnSend: proto.Bool(true), IdleSuspendAfter: durationpb.New(15 * time.Minute)},
		},
	}
	server := newHTTPServer(authentication)
	policySets := &appConfigPolicySetNames{names: []string{"alpha", "zeta"}}
	apphttp.NewAppConfigHandler(config, policySets).RegisterRoutes(server)
	handler := server.Handler(authentication)

	for _, procedure := range []string{
		appb.AppService_ListModels_FullMethodName,
		appb.AppService_ListEnvironmentPresets_FullMethodName,
		appb.AppService_GetFrontendConfig_FullMethodName,
		appb.AppService_GetEnvironmentForm_FullMethodName,
	} {
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, appConnectRequest("/upstream/app"+procedure))
		if response.Code != http.StatusUnauthorized {
			t.Errorf("unauthenticated POST %s status = %d, want 401; body: %s", procedure, response.Code, response.Body.String())
		}
	}

	for _, test := range []struct {
		procedure string
		want      string
	}{
		{
			procedure: appb.AppService_ListModels_FullMethodName,
			want:      `{"grouping":{"groups":[{"id":"local","displayName":"Local","models":["model-a"]}]},"models":[{"model":"model-a","displayName":"Model A","reasoningEfforts":["low","high"],"defaultReasoningEffort":"high"}],"harnesses":[{"harness":"HARNESS_CLAUDE"},{"harness":"HARNESS_CODEX","models":["model-a"]}]}`,
		},
		{
			procedure: appb.AppService_ListEnvironmentPresets_FullMethodName,
			want:      `{"presets":[{"name":"work","newIdentity":{"policySets":["team"]},"sessionPreset":"default","kubernetesVm":{}}],"sessionPresets":{"default":{"harness":"HARNESS_CODEX","model":"model-a","cwd":"/workspace","instructions":"","setupScript":""}}}`,
		},
		{
			procedure: appb.AppService_GetFrontendConfig_FullMethodName,
			want:      `{"frontendConfig":{"authoredThreads":true,"traceSearch":{"grafanaBaseUrl":"https://grafana.example.test/","tempoDatasourceUid":"fixture-tempo","deploymentEnvironment":"fixture"},"langfuseSearch":{"baseUrl":"https://langfuse.example.test/","projectId":"fixture-project","sessionMetadataKey":"session","environmentIdentityMetadataKey":"identity","environmentIdentityUidMetadataKey":"identity_uid"},"headlamp":{"baseUrl":"https://headlamp.example.test/","clusterName":"fixture"}}}`,
		},
		{
			procedure: appb.AppService_GetEnvironmentForm_FullMethodName,
			want:      `{"policySets":["alpha","zeta"],"newEnvironmentDefaults":{"wakeOnSend":true,"idleSuspendAfter":"900s"}}`,
		},
	} {
		request := appConnectRequest("/upstream/app" + test.procedure)
		fixture.Authorize(request)
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, request)
		if response.Code != http.StatusOK {
			t.Fatalf("POST %s status = %d, want 200; body: %s", test.procedure, response.Code, response.Body.String())
		}
		var got, want any
		if err := json.Unmarshal(response.Body.Bytes(), &got); err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal([]byte(test.want), &want); err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("POST %s body = %v, want %v", test.procedure, got, want)
		}
	}
	if policySets.calls != 1 {
		t.Fatalf("PolicyService name-list calls = %d, want one per form request", policySets.calls)
	}
}

func appConnectRequest(path string) *http.Request {
	request := httptest.NewRequest(http.MethodPost, path, strings.NewReader("{}"))
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Accept", "application/json")
	request.Header.Set("Connect-Protocol-Version", "1")
	return request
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

func TestEnvironmentFormReturnsUnavailableWhenPolicyServiceFails(t *testing.T) {
	fixture := testauth.New(t)
	authentication := fixture.Auth
	server := newHTTPServer(authentication)
	policySets := &appConfigPolicySetNames{err: errors.New("policy backend unavailable")}
	apphttp.NewAppConfigHandler(settings.Config{}, policySets).RegisterRoutes(server)
	request := appConnectRequest("/upstream/app" + appb.AppService_GetEnvironmentForm_FullMethodName)
	fixture.Authorize(request)
	response := httptest.NewRecorder()
	server.Handler(authentication).ServeHTTP(response, request)
	if response.Code != http.StatusServiceUnavailable {
		t.Fatalf("GetEnvironmentForm status = %d, want 503; body: %s", response.Code, response.Body.String())
	}
}
