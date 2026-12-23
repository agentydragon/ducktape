package controlplane

import (
	"strings"
	"testing"

	"github.com/agentydragon/ducktape/agentplane/net/peertls"
)

func TestEnvironmentServiceDelegationAllowsReadsAndResumeWithoutConnectionProvenance(t *testing.T) {
	base := `environment_service:
  sandbox_ownership_duration: 120s
  sandbox_writer_timeout: 45s
  minimum_idle_suspend_after: 60s
  policy_namespace: agentplane
  rpc:
    listen_address: ":8082"
    tls: {cert_file: /tmp/server-cert, key_file: /tmp/server-key}
    spiffe: {ca_file: /tmp/ca}
  service_delegation:
    actors: [{spiffe_id: "spiffe://agentplane/actions"}]
    methods: [/agentplane.environments.v1.EnvironmentService/ListEnvironments, /agentplane.environments.v1.EnvironmentService/ResumeEnvironment]
`
	t.Setenv(configFileEnv, settingsFile(t, baseSettings+base))
	c, err := LoadConfig()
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
			if _, err := LoadConfig(); err == nil {
				t.Fatal("invalid EnvironmentService delegation was accepted")
			}
		})
	}
}
