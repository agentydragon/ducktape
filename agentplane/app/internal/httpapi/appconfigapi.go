// Package httpapi owns shared route registration contracts and response helpers. Feature routes
// stay with their resource packages; this package owns no backend state.
package httpapi

import (
	"context"
	"maps"
	"net/http"
	"slices"
	"sort"

	apppb "github.com/agentydragon/ducktape/agentplane/app/appservicepb"
	"github.com/agentydragon/ducktape/agentplane/app/internal/settings"
	policypb "github.com/agentydragon/ducktape/agentplane/policy/v1"
	sessionpb "github.com/agentydragon/ducktape/agentplane/proto/session"
	"github.com/grpc-ecosystem/grpc-gateway/v2/runtime"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/emptypb"
)

// RouteRegistrar mounts routes on the app's authenticated HTTP server.
type RouteRegistrar interface {
	RegisterRawRoute(pattern string, handler http.Handler, operatorOnly bool)
}

// PolicySetNameReader lists the policy sets visible to the app's Sandbox form.
type PolicySetNameReader interface {
	ListPolicySetNames(context.Context, *policypb.ListPolicySetNamesRequest, ...grpc.CallOption) (*policypb.ListPolicySetNamesResponse, error)
}

// AppConfigHandler serves browser-safe configuration through generated AppService routes.
type AppConfigHandler struct {
	apppb.UnimplementedAppServiceServer
	config         settings.Config
	policySetNames PolicySetNameReader
}

// NewAppConfigHandler creates a handler from the deployment settings and policy name reader.
func NewAppConfigHandler(config settings.Config, policySetNames PolicySetNameReader) *AppConfigHandler {
	return &AppConfigHandler{config: config, policySetNames: policySetNames}
}

// RegisterRoutes mounts the generated AppService configuration routes.
func (h *AppConfigHandler) RegisterRoutes(server RouteRegistrar) error {
	gateway := runtime.NewServeMux()
	if err := apppb.RegisterAppServiceHandlerServer(context.Background(), gateway, h); err != nil {
		return err
	}
	const prefix = "/upstream/app-config"
	server.RegisterRawRoute("GET "+prefix+"/v1/models", http.StripPrefix(prefix, gateway), false)
	server.RegisterRawRoute("GET "+prefix+"/v1/presets", http.StripPrefix(prefix, gateway), false)
	server.RegisterRawRoute("GET "+prefix+"/v1/frontend-config", http.StripPrefix(prefix, gateway), false)
	server.RegisterRawRoute("GET "+prefix+"/v1/sandbox-form", http.StripPrefix(prefix, gateway), false)
	return nil
}

func (h *AppConfigHandler) GetSandboxForm(ctx context.Context, _ *apppb.GetSandboxFormRequest) (*apppb.GetSandboxFormResponse, error) {
	if h.policySetNames == nil {
		return nil, status.Error(codes.Unavailable, "Policy access is unavailable")
	}
	sets, err := h.policySetNames.ListPolicySetNames(ctx, &policypb.ListPolicySetNamesRequest{})
	if err != nil {
		return nil, status.Error(codes.Unavailable, "Policy access is unavailable")
	}
	configured := h.config.Settings.GetNewSandboxDefaults()
	defaults := &apppb.NewSandboxDefaults{WakeOnSend: configured.GetWakeOnSend()}
	if configured.IdleSuspendAfterSeconds != nil {
		defaults.IdleSuspendAfterSeconds = proto.Int64(int64(configured.GetIdleSuspendAfterSeconds()))
	}
	return &apppb.GetSandboxFormResponse{
		PolicySets: sets.GetNames(), NewSandboxDefaults: defaults,
	}, nil
}

func (h *AppConfigHandler) ListModels(context.Context, *emptypb.Empty) (*apppb.ListModelsResponse, error) {
	response := &apppb.ListModelsResponse{}
	for _, model := range h.config.Models.Models {
		response.Models = append(response.Models, &apppb.ModelOption{
			Model: model.Model, DisplayName: model.DisplayName,
			ReasoningEfforts: model.ReasoningEfforts, DefaultReasoningEffort: model.DefaultReasoningEffort,
		})
	}

	harnessNames := make([]string, 0, len(h.config.Models.Harnesses))
	for name := range h.config.Models.Harnesses {
		harnessNames = append(harnessNames, name)
	}
	sort.Strings(harnessNames)
	for _, name := range harnessNames {
		value, ok := sessionpb.Harness_value[name]
		if !ok {
			// Config validation rejects unknown names before the server starts.
			continue
		}
		response.Harnesses = append(response.Harnesses, &apppb.HarnessModelOffers{
			Harness: sessionpb.Harness(value), Models: h.config.Models.Harnesses[name],
		})
	}
	return response, nil
}

func (h *AppConfigHandler) ListSandboxPresets(context.Context, *emptypb.Empty) (*apppb.ListSandboxPresetsResponse, error) {
	response := &apppb.ListSandboxPresetsResponse{}
	presets := h.config.Settings.GetSandboxPresets()
	// Listed by name: a settings map keeps no order.
	for _, name := range slices.Sorted(maps.Keys(presets)) {
		preset := presets[name]
		// The ThreadPreset resolves into the same complete SessionDefaults used when a thread is opened.
		thread := h.config.Settings.GetThreadPresets()[preset.GetThreadPreset()]
		defaults := &apppb.SessionDefaults{
			Model: thread.GetModel(), Cwd: thread.GetCwd(), Instructions: thread.GetInstructions(),
			SetupScript: thread.GetSetupScript(), ReasoningEffort: thread.ReasoningEffort,
		}
		if value, ok := sessionpb.Harness_value[thread.GetHarness()]; ok {
			defaults.Harness = sessionpb.Harness(value)
		}
		response.Presets = append(response.Presets, &apppb.SandboxPreset{
			Name: name, Title: preset.GetTitle(), Template: preset.GetTemplate(),
			PolicySets: preset.GetPolicySets(), InboxTags: preset.GetInboxTags(),
			SessionDefaults: defaults, Bootstrap: preset.GetBootstrap(),
		})
	}
	return response, nil
}

func (h *AppConfigHandler) GetFrontendConfig(context.Context, *apppb.GetFrontendConfigRequest) (*apppb.GetFrontendConfigResponse, error) {
	configured := h.config.Settings.GetFrontendConfig()
	config := &apppb.FrontendConfig{}
	if settings := configured.GetTraceSearch(); settings != nil {
		config.TraceSearch = &apppb.TraceSearchSettings{
			GrafanaBaseUrl: settings.GetGrafanaBaseUrl(), TempoDatasourceUid: settings.GetTempoDatasourceUid(),
			DeploymentEnvironment: settings.GetDeploymentEnvironment(),
		}
	}
	if settings := configured.GetLangfuseSearch(); settings != nil {
		config.LangfuseSearch = &apppb.LangfuseSearchSettings{
			BaseUrl: settings.GetBaseUrl(), ProjectId: settings.GetProjectId(),
			SessionMetadataKey:            settings.GetSessionMetadataKey(),
			SandboxIdentityMetadataKey:    settings.GetSandboxIdentityMetadataKey(),
			SandboxIdentityUidMetadataKey: settings.GetSandboxIdentityUidMetadataKey(),
		}
	}
	if settings := configured.GetHeadlamp(); settings != nil {
		config.Headlamp = &apppb.HeadlampSettings{BaseUrl: settings.GetBaseUrl(), ClusterName: settings.GetClusterName()}
	}
	return &apppb.GetFrontendConfigResponse{FrontendConfig: config}, nil
}
