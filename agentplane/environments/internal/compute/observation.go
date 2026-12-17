// Package compute describes infrastructure evidence independently of Runtime connectivity.
package compute

// Assignment identifies the installation and Environment being observed.
type Assignment struct {
	EnvironmentUID string
	Installation   string
}

type WorkloadRef struct {
	ResourceUID    string
	IncarnationUID string
}

// RuntimeCandidate identifies a possible connection, not permission to forward.
type RuntimeCandidate struct {
	Address      string
	CredentialID string
}

type Phase string

const (
	Unknown  Phase = "Unknown"
	Starting Phase = "Starting"
	Running  Phase = "Running"
	Stopping Phase = "Stopping"
	Stopped  Phase = "Stopped"
)

type ComputeState struct {
	Assignment Assignment
	Phase      Phase
	Workload   WorkloadRef
	Candidate  *RuntimeCandidate
}
