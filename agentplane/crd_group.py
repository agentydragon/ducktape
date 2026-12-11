"""Agentplane's API group; also the domain of every Agentplane label and annotation.

Python reads `GROUP` here. The Go API packages spell the same group in their own `scheme.go` constants
(`policy`, `egress`, `identity/credentials`, and `sandboxes` under each service's `api/`).
Label and annotation keys are `{GROUP}/<name>`, or a subdomain of it for one component's own keys (`app.{GROUP}`,
`sandbox-actions.{GROUP}`).
"""

GROUP = "agentplane.allegedly.works"
VERSION = "v1alpha1"
