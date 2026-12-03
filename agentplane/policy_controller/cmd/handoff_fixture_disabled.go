//go:build !workload_handoff_fixture

package main

import policyrpc "github.com/agentydragon/ducktape/agentplane/policy_controller/internal/rpc"

func runHandoffFixtureCommand([]string) (bool, error) { return false, nil }
func enableHandoffFixture(*policyrpc.Service)         {}
