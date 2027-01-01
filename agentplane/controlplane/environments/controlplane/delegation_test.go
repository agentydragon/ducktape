package controlplane

import (
	"strings"
	"testing"

	"buf.build/go/protovalidate"
	"google.golang.org/protobuf/proto"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/environmentsconfig"
	"github.com/agentydragon/ducktape/agentplane/identity/auth/delegationconfig"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
)

func TestEnvironmentServiceDelegationAllowsReadsAndResumeWithoutConnectionProvenance(t *testing.T) {
	base := `environment_service:
  environment_ownership_duration: 120s
  environment_writer_timeout: 45s
  minimum_idle_suspend_after: 60s
  policy_namespace: agentplane
  service_delegation:
    actors: [{spiffe_id: "spiffe://agentplane/actions"}]
    methods: [/agentplane.environments.v1.EnvironmentService/ListEnvironments, /agentplane.environments.v1.EnvironmentService/GetEnvironmentByName, /agentplane.environments.v1.EnvironmentService/ResumeEnvironment]
`
	t.Setenv(configFileEnv, settingsFile(t, baseSettings+base))
	c, err := LoadControlPlaneConfig(testDatabaseURL)
	if err != nil {
		t.Fatal(err)
	}
	delegation := c.settings.GetEnvironmentService().GetServiceDelegation()
	if actors := delegation.GetActors(); len(actors) != 1 || actors[0].GetSpiffeId() != peertls.ActionsURI {
		t.Fatalf("EnvironmentService service delegation = %v", delegation)
	}

	for name, settings := range map[string]string{
		"mutation method":    strings.Replace(base, "/agentplane.environments.v1.EnvironmentService/ListEnvironments", "/agentplane.environments.v1.EnvironmentService/CreateEnvironment", 1),
		"Identity URI actor": strings.Replace(base, "spiffe://agentplane/actions", "spiffe://agentplane/test/sandbox/credential-id", 1),
	} {
		t.Run(name, func(t *testing.T) {
			t.Setenv(configFileEnv, settingsFile(t, baseSettings+settings))
			if _, err := LoadControlPlaneConfig(testDatabaseURL); err == nil {
				t.Fatal("invalid EnvironmentService delegation was accepted")
			}
		})
	}
}

// Executor has no Action methods, so an Executor grant delegates only what it lists.
func TestExecutorDelegationNamesItsMethods(t *testing.T) {
	executor := func(methods ...string) *environmentsconfig.RuntimeProxy_IdentityExecutor {
		return &environmentsconfig.RuntimeProxy_IdentityExecutor{ServiceDelegation: &delegationconfig.ServiceDelegation{
			Actors:  []*delegationconfig.ServiceDelegator{{SpiffeId: proto.String(peertls.ActionsURI)}},
			Methods: methods,
		}}
	}
	if err := protovalidate.Validate(executor("/test.Executor/TestMethod")); err != nil {
		t.Fatalf("an Executor grant naming a method was refused: %v", err)
	}
	if err := protovalidate.Validate(executor()); err == nil {
		t.Fatal("an Executor grant naming no methods was accepted")
	}
}

func TestProcessDelegationOnlyGrantsAnnotatedMethods(t *testing.T) {
	grant := &delegationconfig.ServiceDelegation{
		ToolHosts: proto.Bool(true),
		Actors:    []*delegationconfig.ServiceDelegator{{SpiffeId: proto.String(peertls.ActionsURI)}},
	}
	cfg := &environmentsconfig.RuntimeProxy_IdentityExecutor{ProcessDelegation: grant}
	if err := protovalidate.Validate(cfg); err != nil {
		t.Fatal(err)
	}
	grant.Methods = []string{"/test.Executor/TestMethod"}
	if err := protovalidate.Validate(cfg); err == nil {
		t.Fatal("process delegation admitted an additional method")
	}
}

func TestToolHostOnlyGrant(t *testing.T) {
	grant := &delegationconfig.ServiceDelegation{ToolHosts: proto.Bool(true)}
	cfg := &environmentsconfig.RuntimeProxy_IdentityExecutor{ProcessDelegation: grant}
	if err := protovalidate.Validate(cfg); err != nil {
		t.Fatal(err)
	}
	grant.Methods = []string{"/test.Executor/TestMethod"}
	if err := protovalidate.Validate(grant); err == nil {
		t.Fatal("tool hosts admitted on explicitly named methods")
	}
	if err := protovalidate.Validate(&delegationconfig.ServiceDelegation{}); err == nil {
		t.Fatal("accepted an empty grant")
	}
}
