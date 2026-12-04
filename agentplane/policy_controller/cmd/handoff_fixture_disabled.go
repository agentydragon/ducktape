//go:build !workload_handoff_fixture

package main

import (
	"time"

	"github.com/agentydragon/ducktape/agentplane/identity/credentials/issuer"
	"github.com/agentydragon/ducktape/agentplane/policy_controller/internal/identitystore"
	policyrpc "github.com/agentydragon/ducktape/agentplane/policy_controller/internal/rpc"
	"sigs.k8s.io/controller-runtime/pkg/manager"
)

func configureHandoffFixtureIssuer(config, manager.Manager, *issuer.Reconciler, *identitystore.Store, time.Duration) error {
	return nil
}

func runHandoffFixtureCommand([]string) (bool, error) { return false, nil }
func enableHandoffFixture(*policyrpc.Service)         {}
