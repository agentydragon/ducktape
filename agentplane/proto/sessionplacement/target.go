// Package sessionplacement builds Session placements and reads their target environments.
package sessionplacement

import sessionpb "github.com/agentydragon/ducktape/agentplane/proto/session"

// ForHarness places a Session on an exact environment. The central sampler
// uses the environment as its executor. Other harnesses run there directly.
// Callers validate the harness and resolve the environment before placement.
func ForHarness(harness sessionpb.Harness, target *sessionpb.ExactEnvironment) *sessionpb.SessionPlacement {
	if harness == sessionpb.Harness_HARNESS_CENTRAL_SAMPLER {
		return &sessionpb.SessionPlacement{Kind: &sessionpb.SessionPlacement_CentralSamplerV1{
			CentralSamplerV1: &sessionpb.CentralSamplerV1Placement{ExecutorEnvironment: target},
		}}
	}
	return &sessionpb.SessionPlacement{Kind: &sessionpb.SessionPlacement_EnvironmentHosted{
		EnvironmentHosted: &sessionpb.EnvironmentHostedPlacement{Environment: target, Harness: harness},
	}}
}

// Target returns the hosted environment or the central sampler's executor environment.
// An absent target remains nil so callers can apply their own admission or display rules.
func Target(placement *sessionpb.SessionPlacement) *sessionpb.ExactEnvironment {
	if hosted := placement.GetEnvironmentHosted(); hosted != nil {
		return hosted.GetEnvironment()
	}
	return placement.GetCentralSamplerV1().GetExecutorEnvironment()
}
