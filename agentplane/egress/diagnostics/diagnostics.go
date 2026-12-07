// Package diagnostics defines the egress proxy's refusal header.
package diagnostics

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
)

const (
	Header  = "X-Agentplane-Egress"
	Egress  = "egress"
	Sidecar = "sidecar"

	PolicyCheck              = "policy-check"
	DestinationResolution    = "destination-resolution"
	AdmissionOrIdentityCheck = "admission-or-identity-check"
	IdentityCheck            = "identity-check"
	DestinationConnect       = "destination-connect"
	ClientHandoff            = "client-handoff"

	Unavailable        = "unavailable"
	Failed             = "failed"
	ConnectionRefused  = "connection-refused"
	TimedOut           = "timed-out"
	Canceled           = "canceled"
	NetworkUnreachable = "network-unreachable"
	HostUnresolved     = "host-unresolved"
)

// Refusal is the JSON diagnostic sent by an egress proxy or its sidecar.
// Stage and Cause are optional, bounded categories, and unknown values are reserved for future use.
type Refusal struct {
	Source string `json:"source"`
	Reason string `json:"reason"`
	Stage  string `json:"stage,omitempty"`
	Cause  string `json:"cause,omitempty"`
}

// Encode serializes the string-only diagnostic, which cannot fail JSON marshaling.
func Encode(value Refusal) string {
	encoded, err := json.Marshal(value)
	if err != nil {
		panic(err)
	}
	return string(encoded)
}

// WriteRefusal writes a diagnostic header and a readable body from the same data.
func WriteRefusal(w http.ResponseWriter, status int, refusal Refusal) {
	w.Header().Set(Header, Encode(refusal))
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(status)
	var body strings.Builder
	fmt.Fprintf(&body, "Agentplane %s refusal: %s", refusal.Source, refusal.Reason)
	if refusal.Stage != "" {
		fmt.Fprintf(&body, "; stage: %s", refusal.Stage)
	}
	if refusal.Cause != "" {
		fmt.Fprintf(&body, "; cause: %s", refusal.Cause)
	}
	fmt.Fprintln(w, body.String())
}
