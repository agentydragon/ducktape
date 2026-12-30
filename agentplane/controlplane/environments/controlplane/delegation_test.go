package controlplane

import (
	"strings"
	"testing"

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
