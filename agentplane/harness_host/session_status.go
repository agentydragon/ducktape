// Package harnesshost names the HarnessHost Session status response header.
package harnesshost

// CLEANUP(added 2026-12-29): Stop sending this header once every reader's pinned image
// no longer requires it (the Dispatcher's activity watch and the Runtime proxy).
const (
	SessionVersionMetadataKey = "x-agentplane-harness-host-session-version"
	SessionVersion            = "1"
)
