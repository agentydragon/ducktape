"""Agentplane's API group; also the domain of every Agentplane label and annotation.

Python uses the same group as the Agentplane API types.
Label and annotation keys are `{GROUP}/<name>`, or a subdomain of it for one component's own keys (`app.{GROUP}`,
`sandbox-actions.{GROUP}`).
"""

GROUP = "agentplane.allegedly.works"
VERSION = "v1alpha1"
