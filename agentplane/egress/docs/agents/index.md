# Agentplane egress

> Discover your ServiceAccount's effective outbound access and credential presentation without obtaining real credentials.

Run `agentplane egress rules` (`--json` prints the response unmodified). It shows your authenticated
`subject` (a ServiceAccount) or `identity` (name and UID; the values `session-dispatcher create --identity --identity-uid` takes) and effective policies: the hosts, methods and paths each rule allows, and any credential's
identity, description, exact placeholder and presentation targets. A rule without a credential allows
access without substituting one. No policies means no egress.

PolicySets can bundle egress, Action auto-approval and Kubernetes rules; PolicyBindings attach them
to a ServiceAccount and may expire. The live rules describe effective egress, not every available
grant. A Session ID, launch preset, or credential name does not establish access.

Preserve the configured proxy and CA trust. Send exact placeholders in their declared presentation.
Substituted tokens never reach you, the proxy cannot be bypassed, and substitution only resolves for
credentials bound to your Identity — these hold by construction, so working around them is futile.
A placeholder is inert outside the substitution path and harmless to print or share.
Prefer existing allowed credentials, standing Kubernetes
permissions, or auto-approved Actions before requesting an Action that needs manual approval.

## Workflows

- `/egress/credentials.md`: Read before using an unfamiliar credential or diagnosing a failed proxied call.

## Reference

- `agentplane egress rules --json`: Your current destinations, request scopes, credential identities, and presentation targets.
- `egress_rules__GetRules`: the same response, for a caller without a shell.
- `egress_admin__ListDecisions` with your `identity_uid`: the requests the proxy allowed or refused for you.
  `egress_admin__GetHealth` reads the proxy's readiness. Call them directly: they run as your Identity. From a
  shell, use `agentplane rpc egress_admin ListDecisions '{"filter":{"identityUid":"UID"}}'`.
