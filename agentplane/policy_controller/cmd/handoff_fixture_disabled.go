//go:build !workload_handoff_fixture

package main

import (
	"github.com/agentydragon/ducktape/agentplane/identity/credentials/issuer"
	"github.com/agentydragon/ducktape/agentplane/policy_controller/internal/identitystore"
	policyrpc "github.com/agentydragon/ducktape/agentplane/policy_controller/internal/rpc"
)

func configureHandoffFixtureIssuer(*issuer.Reconciler, *identitystore.Store) {}

func runHandoffFixtureCommand([]string) (bool, error) { return false, nil }
func enableHandoffFixture(*policyrpc.Service)         {}
