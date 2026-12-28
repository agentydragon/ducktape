// Package httpapi owns shared route registration contracts and response helpers. Feature routes
// stay with their resource packages; this package owns no backend state.
package httpapi

import (
	"context"
	"net/http"
	"sort"

	apppb "github.com/agentydragon/ducktape/agentplane/app/api/appservicepb"
	"github.com/agentydragon/ducktape/agentplane/app/internal/settings"
	"github.com/agentydragon/ducktape/agentplane/app/publicconfig"
	"github.com/agentydragon/ducktape/agentplane/grpc/rpcerror"
	"github.com/agentydragon/ducktape/agentplane/policy/api/policypb"
	sessionpb "github.com/agentydragon/ducktape/agentplane/proto/session"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/durationpb"
)

// RouteRegistrar mounts routes on the app's authenticated HTTP server.
type RouteRegistrar interface {
	RegisterRawRoute(pattern string, handler http.Handler, operatorOnly bool)
}

// PolicySetNameReader lists the policy sets visible to the app's Environment form.
type PolicySetNameReader interface {
	ListPolicySetNames(context.Context, *policypb.ListPolicySetNamesRequest, ...grpc.CallOption) (*policypb.ListPolicySetNamesResponse, error)
}

// AppConfigHandler serves browser-safe configuration through generated AppService routes.
type AppConfigHandler struct {
	config         settings.Config
	policySetNames PolicySetNameReader
}

// NewAppConfigHandler creates a handler from the deployment settings and policy name reader.
func NewAppConfigHandler(config settings.Config, policySetNames PolicySetNameReader) *AppConfigHandler {
	return &AppConfigHandler{config: config, policySetNames: policySetNames}
}

// RegisterRoutes mounts the generated AppService configuration routes.
func (h *AppConfigHandler) RegisterRoutes(server RouteRegistrar) {
	RegisterUnary(server, apppb.AppService_ListModels_FullMethodName, h.ListModels, false)
	RegisterUnary(server, apppb.AppService_ListEnvironmentPresets_FullMethodName, h.ListEnvironmentPresets, false)
	RegisterUnary(server, apppb.AppService_GetFrontendConfig_FullMethodName, h.GetFrontendConfig, false)
	RegisterUnary(server, apppb.AppService_GetEnvironmentForm_FullMethodName, h.GetEnvironmentForm, false)
}

func (h *AppConfigHandler) GetEnvironmentForm(ctx context.Context, _ *apppb.GetEnvironmentFormRequest) (*apppb.GetEnvironmentFormResponse, error) {
	if h.policySetNames == nil {
		return nil, status.Error(codes.Unavailable, "Policy access is unavailable")
	}
	sets, err := h.policySetNames.ListPolicySetNames(ctx, &policypb.ListPolicySetNamesRequest{})
	if err != nil {
		return nil, rpcerror.Fail(ctx, codes.Unavailable, "Policy access is unavailable", err)
	}
	configured := h.config.Settings.GetNewEnvironmentDefaults()
	defaults := &publicconfig.NewEnvironmentDefaults{WakeOnSend: configured.WakeOnSend}
	if idle, ok := h.config.IdleSuspendAfter(); ok {
		defaults.IdleSuspendAfter = durationpb.New(idle)
	}
	return &apppb.GetEnvironmentFormResponse{
		PolicySets: sets.GetNames(), NewEnvironmentDefaults: defaults,
	}, nil
}

func (h *AppConfigHandler) ListModels(context.Context, *apppb.ListModelsRequest) (*apppb.ListModelsResponse, error) {
	catalog := h.config.Settings.GetModels()
	response := &apppb.ListModelsResponse{Models: catalog.GetModels()}
	if groups := catalog.GetRouteGroups(); len(groups) > 0 {
		response.Grouping = &apppb.RouteGrouping{Groups: groups}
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

func (h *AppConfigHandler) ListEnvironmentPresets(context.Context, *apppb.ListEnvironmentPresetsRequest) (*apppb.ListEnvironmentPresetsResponse, error) {
	response := &apppb.ListEnvironmentPresetsResponse{
		Presets: h.config.Settings.GetEnvironmentPresetList(), SessionPresets: map[string]*publicconfig.SessionPreset{},
	}
	for _, preset := range response.Presets {
		response.SessionPresets[preset.GetSessionPreset()] = h.config.Settings.GetSessionPresets()[preset.GetSessionPreset()]
	}
	return response, nil
}

func (h *AppConfigHandler) GetFrontendConfig(context.Context, *apppb.GetFrontendConfigRequest) (*apppb.GetFrontendConfigResponse, error) {
	return &apppb.GetFrontendConfigResponse{FrontendConfig: h.config.Settings.GetFrontendConfig()}, nil
}
