# Agentplane guides

These guides describe Agentplane workflows. Live service APIs provide current operations,
permissions and deployment-specific settings.

- [Operating guidance](platform.md): platform rules and waiting for notifications.
- [Actions](actions/llms.txt): discovery, submission, delegation and recovery.
- [Egress](egress/llms.txt): credentials and proxy refusals.
- [Notifications](notifications/llms.txt): subscriptions, inboxes, GitHub and messages.

CLI: `agentplane actions guide`, `agentplane egress guide`, or `agentplane notifications guide`.
MCP: `get_guide(name="actions")`, `get_guide(name="egress")`, or
`get_guide(name="notifications")`; request a page by its relative name, for example
`get_guide(name="egress/credentials")`.
