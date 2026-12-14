package maintenance

import _ "embed"

// HealthSQL is the staging primary probe for the operator's guard publisher.
//
//go:embed health.sql
var HealthSQL string
