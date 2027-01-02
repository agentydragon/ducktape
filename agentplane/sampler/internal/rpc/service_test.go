package rpc

import (
	"errors"
	"strings"
	"testing"

	harnesshostpb "github.com/agentydragon/ducktape/agentplane/harness_host/harnesshostpb"
	sessionpb "github.com/agentydragon/ducktape/agentplane/proto/session"
	sampleradminpb "github.com/agentydragon/ducktape/agentplane/sampler/api/sampleradminpb"
	"github.com/agentydragon/ducktape/agentplane/sampler/samplerconfig"
	"google.golang.org/protobuf/proto"

	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/sessionstore"
	"github.com/agentydragon/ducktape/agentplane/sampler/protocol"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
)

func TestAdmissionRequiresAllowedServiceSVID(t *testing.T) {
	for _, tc := range []struct {
		name, actor string
		bearer      bool
		noPeer      bool
		want        codes.Code
	}{
		{name: "accepted service", actor: peertls.SessionsURI, want: codes.OK},
		{name: "unlisted service", actor: peertls.ActionsURI, want: codes.PermissionDenied},
		{name: "former combined service role", actor: peertls.SessionDispatcherURI, want: codes.PermissionDenied},
		{name: "bearer beside certificate", actor: peertls.SessionsURI, bearer: true, want: codes.Unauthenticated},
		{name: "bearer without certificate", bearer: true, noPeer: true, want: codes.Unauthenticated},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			if !tc.noPeer {
				ctx = serviceContext(t, tc.actor)
			}
			if tc.bearer {
				ctx = metadata.NewIncomingContext(ctx, metadata.Pairs("authorization", "Bearer test-token"))
			}
			settings := fixtureSettings()
			host := HarnessHost{Sampler: Sampler{Settings: settings}}
			admitted, cancel, owner, err := host.admitted(ctx, harnesshostpb.HarnessHost_CreateSession_FullMethodName)
			defer cancel()
			if status.Code(err) != tc.want {
				t.Fatalf("admission=%v,want=%s", err, tc.want)
			}
			if tc.want == codes.OK {
				if owner != peertls.SessionsURI {
					t.Fatalf("owner=%q", owner)
				}
				if _, err := auth.Caller(admitted); err == nil {
					t.Fatal("service obtained account proof")
				}
			}
		})
	}
}

func TestMidRequestInputCapabilityRequiresDispatcherAndSettings(t *testing.T) {
	settings := fixtureSettings()
	settings.Executor = nil
	admin := SamplerAdmin{Sampler: Sampler{Settings: settings}}
	dispatcher := serviceContext(t, peertls.SessionsURI)
	request := &sampleradminpb.CheckMidRequestInputSupportRequest{}
	if _, err := admin.CheckMidRequestInputSupport(dispatcher, request); status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("missing Dispatcher route was accepted: %v", err)
	}
	settings.Executor = &samplerconfig.Settings_IdentityExecutor{IdentityExecutor: &samplerconfig.IdentityExecutor{}}
	if _, err := admin.CheckMidRequestInputSupport(dispatcher, request); err != nil {
		t.Fatalf("configured Sampler refused the Dispatcher: %v", err)
	}
	if _, err := admin.CheckMidRequestInputSupport(serviceContext(t, peertls.ActionsURI), request); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("Actions caller could check the Sampler capability: %v", err)
	}
}

func TestSamplerAdminUsesSeparateServiceGrant(t *testing.T) {
	settings := fixtureSettings()
	settings.ServiceCallerMethods.Callers[peertls.ActionsURI] = &samplerconfig.ServiceCallerMethods_Grant{
		Methods: []string{sampleradminpb.SamplerAdminService_Compact_FullMethodName},
	}
	sampler := Sampler{Settings: settings}
	host := HarnessHost{Sampler: sampler}
	admin := SamplerAdmin{Sampler: sampler}
	for _, tc := range []struct {
		actor string
		want  codes.Code
	}{
		{actor: peertls.SessionsURI, want: codes.PermissionDenied},
		{actor: peertls.ActionsURI, want: codes.OK},
	} {
		ctx := serviceContext(t, tc.actor)
		_, cancel, principal, err := admin.admitted(ctx, sampleradminpb.SamplerAdminService_Compact_FullMethodName)
		cancel()
		if status.Code(err) != tc.want {
			t.Fatalf("admin admission for %s=%v, want %s", tc.actor, err, tc.want)
		}
		if tc.want == codes.OK && principal != tc.actor {
			t.Fatalf("admin principal=%q, want %q", principal, tc.actor)
		}
	}
	// Compact and SubmitInput share command handling. Neither grant authorizes the other RPC.
	if _, err := admin.Compact(serviceContext(t, peertls.SessionsURI), &sampleradminpb.CompactRequest{}); status.Code(err) != codes.PermissionDenied {
		t.Errorf("Compact with host grant: %v, want PermissionDenied", err)
	}
	if _, err := host.SubmitInput(serviceContext(t, peertls.ActionsURI), &harnesshostpb.SubmitInputRequest{}); status.Code(err) != codes.PermissionDenied {
		t.Errorf("SubmitInput with admin grant: %v, want PermissionDenied", err)
	}
}

func TestDirectCallerMapRestrictsEachSamplerRPC(t *testing.T) {
	const caller = peertls.SessionsURI
	settings := fixtureSettings()
	settings.ServiceCallerMethods = &samplerconfig.ServiceCallerMethods{
		Callers: map[string]*samplerconfig.ServiceCallerMethods_Grant{
			caller: {Methods: []string{harnesshostpb.HarnessHost_CreateSession_FullMethodName}},
		},
	}
	sampler := Sampler{Settings: settings}
	host := HarnessHost{Sampler: sampler}
	admin := SamplerAdmin{Sampler: sampler}
	ctx := serviceContext(t, caller)
	if _, err := host.CreateSession(ctx, &harnesshostpb.CreateSessionRequest{}); status.Code(err) != codes.InvalidArgument {
		t.Fatalf("granted create did not reach request validation: %v", err)
	}
	if _, err := host.SubmitInput(ctx, &harnesshostpb.SubmitInputRequest{}); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("ungranted submit using same grant: %v", err)
	}
	if _, err := admin.Compact(ctx, &sampleradminpb.CompactRequest{}); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("ungranted admin RPC: %v", err)
	}
}

func TestSamplerErrorsExposeFixedStatus(t *testing.T) {
	for _, c := range []struct {
		err  error
		code codes.Code
	}{{sessionstore.ErrForbidden, codes.PermissionDenied}, {sessionstore.ErrConflict, codes.AlreadyExists}, {protocol.ErrMissing, codes.NotFound}, {protocol.ErrPrecondition, codes.FailedPrecondition}, {protocol.ErrInvalid, codes.InvalidArgument}, {errors.New("secret provider key"), codes.Unavailable}} {
		err := samplerError(t.Context(), c.err)
		if status.Code(err) != c.code {
			t.Fatalf("%v: %v", c.err, err)
		}
		if status.Convert(err).Message() == c.err.Error() {
			t.Fatalf("error detail leaked: %v", err)
		}
	}
}

func TestSessionConfigurationDerivesExecutor(t *testing.T) {
	for _, tc := range []struct {
		name   string
		mutate func(*harnesshostpb.CreateSessionRequest)
		want   codes.Code
	}{
		{name: "placement", want: codes.OK},
		{name: "explicitly empty setup", mutate: func(r *harnesshostpb.CreateSessionRequest) { r.SetupScript = new("") }, want: codes.OK},
		{name: "setup script", mutate: func(r *harnesshostpb.CreateSessionRequest) { r.SetupScript = new("echo setup") }, want: codes.OK},
		{name: "missing placement", mutate: func(r *harnesshostpb.CreateSessionRequest) { r.Spec.Placement = nil }, want: codes.InvalidArgument},
		{name: "native placement", mutate: func(r *harnesshostpb.CreateSessionRequest) {
			r.Spec.Placement.Kind = &sessionpb.SessionPlacement_EnvironmentHosted{EnvironmentHosted: &sessionpb.EnvironmentHostedPlacement{EnvironmentUid: "environment-uid"}}
		}, want: codes.InvalidArgument},
		{name: "missing UID", mutate: func(r *harnesshostpb.CreateSessionRequest) {
			r.Spec.Placement.GetCentralSamplerV1().ExecutorEnvironmentUid = nil
		}, want: codes.InvalidArgument},
		{name: "no Environment", mutate: func(r *harnesshostpb.CreateSessionRequest) {
			r.Spec.Placement.GetCentralSamplerV1().ExecutorEnvironmentUid = nil
			r.Spec.Cwd = ""
		}, want: codes.OK},
		{name: "no Environment with explicitly empty setup", mutate: func(r *harnesshostpb.CreateSessionRequest) {
			r.Spec.Placement.GetCentralSamplerV1().ExecutorEnvironmentUid = nil
			r.Spec.Cwd = ""
			r.SetupScript = new("")
		}, want: codes.InvalidArgument},
		{name: "explicitly empty UID", mutate: func(r *harnesshostpb.CreateSessionRequest) {
			r.Spec.Placement.GetCentralSamplerV1().ExecutorEnvironmentUid = new("")
			r.Spec.Cwd = ""
		}, want: codes.InvalidArgument},
	} {
		t.Run(tc.name, func(t *testing.T) {
			host := HarnessHost{Sampler: Sampler{Settings: fixtureSettings()}}
			request := &harnesshostpb.CreateSessionRequest{
				SessionId: "test-session", Spec: &sessionpb.SessionSpec{Cwd: "/fixture", Placement: &sessionpb.SessionPlacement{Kind: &sessionpb.SessionPlacement_CentralSamplerV1{CentralSamplerV1: &sessionpb.CentralSamplerV1Placement{ExecutorEnvironmentUid: proto.String("environment-uid")}}}},
			}
			if tc.mutate != nil {
				tc.mutate(request)
			}
			original := proto.Clone(request)
			configuration, err := host.sessionConfiguration(request)
			if status.Code(err) != tc.want {
				t.Fatalf("configuration=%v err=%v, want %s", configuration, err, tc.want)
			}
			if !proto.Equal(original, request) {
				t.Fatal("caller request mutated")
			}
			if tc.want == codes.OK {
				if (configuration.SetupScript == nil) != (request.SetupScript == nil) || configuration.GetSetupScript() != request.GetSetupScript() {
					t.Fatalf("stored setup_script = %v, want %v", configuration, request)
				}
				destination := configuration.GetExecutor()
				if request.Spec.Placement.GetCentralSamplerV1().ExecutorEnvironmentUid == nil {
					if destination != nil {
						t.Fatalf("executor for Session without an Environment = %v", destination)
					}
					return
				}
				if destination.GetTarget().GetNamespace() != "" || destination.GetTarget().GetName() != "" || destination.GetTarget().GetUid() != "environment-uid" || destination.GetOwner() != nil || configuration.GetExpectedIncarnationUid() != "" {
					t.Fatalf("configuration=%v", configuration)
				}
			}
		})
	}
}

func TestCreateSessionReportsUnsupportedModelAndEffort(t *testing.T) {
	for _, tc := range []struct {
		name, model, effort, field string
	}{
		{name: "unknown model", model: "missing-model", effort: "high", field: "model"},
		{name: "unsupported effort", model: "test-model", effort: "medium", field: "reasoning effort"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			host := HarnessHost{Sampler: Sampler{Settings: fixtureSettings()}}
			request := &harnesshostpb.CreateSessionRequest{
				SessionId: "b59b1e1b-f98e-4eef-88c4-c98bb458163a",
				Spec: &sessionpb.SessionSpec{
					Cwd: "/fixture", Model: tc.model, ReasoningEffort: tc.effort,
					Placement: &sessionpb.SessionPlacement{Kind: &sessionpb.SessionPlacement_CentralSamplerV1{CentralSamplerV1: &sessionpb.CentralSamplerV1Placement{ExecutorEnvironmentUid: proto.String("environment-uid")}}},
				},
			}
			_, err := host.CreateSession(serviceContext(t, peertls.SessionsURI), request)
			if status.Code(err) != codes.InvalidArgument || !strings.Contains(status.Convert(err).Message(), tc.field) {
				t.Fatalf("CreateSession error = %v, want InvalidArgument identifying %s", err, tc.field)
			}
		})
	}
}
