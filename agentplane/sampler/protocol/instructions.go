package protocol

import _ "embed"

// BaseInstructions is the Sampler's provider-independent harness guidance.
//
//go:embed base_instructions.txt
var BaseInstructions string
