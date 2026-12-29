// Package observedstate defines the values of the Environment descriptor's suspension fields.
package observedstate

type SuspendedBy string

const (
	// The controller suspended the Environment because its runner stayed idle for `spec.idleSuspendAfter`.
	SuspendedByIdle SuspendedBy = "Idle"
	// A requester cleared `spec.running`.
	SuspendedByRequested SuspendedBy = "Requested"
)

type StopStage string

const (
	// The controller is sealing the current incarnation's Sessions before it stops or deletes it. A
	// Environment resumed meanwhile still waits for the seal and gets a new incarnation.
	StopStageQuiescing StopStage = "Quiescing"
	// The Environment is being deleted and has no Session left to seal; the controller deletes its
	// workload and runner credentials.
	StopStageDeleting StopStage = "Deleting"
	// No Pod or VM runs; the state volume is kept.
	StopStageStopped StopStage = "Stopped"
)
