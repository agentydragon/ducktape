// Package policyservice keeps the Notifications test API stable while using the production
// Policy Controller implementation.
package policyservice

import (
	"testing"

	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	"github.com/agentydragon/ducktape/agentplane/policy/identitycache"
	common "github.com/agentydragon/ducktape/agentplane/policy_controller/testing/policyservice"
	"k8s.io/client-go/rest"
)

func Serve(t *testing.T, config *rest.Config, namespace string) identitycache.Peer {
	return common.Serve(t, config, namespace, peertls.NotificationsURI)
}
