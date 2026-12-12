# Agentplane egress

> Discover your ServiceAccount's effective outbound access and credential presentation without obtaining real credentials.

Run `agentplane egress rules` (`--json` prints the response unmodified). It shows your authenticated
`subject` (a ServiceAccount) or `identity` (name and UID; the values `session-dispatcher create --identity --identity-uid` takes) and effective policies: the hosts, methods and paths each rule allows, and any credential's
identity, description, exact placeholder and presentation targets. A rule without a credential allows
access without substituting one. No policies means no egress.

PolicySets can bundle egress, Action auto-approval and Kubernetes rules; PolicyBindings attach them
to a ServiceAccount and may expire. The live rules describe effective egress, not every available
grant. A Session ID, launch preset, or credential name does not establish access.

Preserve the configured proxy and CA trust. Send exact placeholders in their declared presentation;
never obtain substituted tokens, bypass the proxy, or disable certificate verification. A placeholder
is inert outside the substitution path. Prefer existing allowed credentials, standing Kubernetes
permissions, or auto-approved Actions before requesting an Action that needs manual approval.

## Workflows

- `agentplane guide /egress/credentials.md`: Read before using an unfamiliar credential or diagnosing a failed proxied call.

## Reference

- `agentplane egress rules --json`: Your current destinations, request scopes, credential identities, and presentation targets.
