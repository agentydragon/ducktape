# Remaining Agentplane operational limits

## Frontend

- [ ] Review the [initial workset and receipt lookup](../frontend/sessions/commands/dispatch_workset.ts) deadlines (60 s and 15 s) and the [catch-up deadline](../frontend/sessions/commands/dispatch_watch.ts) (60 s).
- [ ] Review the [dispatch batch](../frontend/sessions/dispatcher_client.ts) of 16, [128 retained local commands](../frontend/sessions/commands/local_commands.ts) and [initial watch filter](../frontend/sessions/commands/dispatch_watch.ts) of 1,000 IDs.
- [ ] Review the [Environment console](../frontend/environments/console_text.ts) limit of 200,000 characters.

## Other fixed constraints

- [Runtime](../env/runtime/supervision/command_socket.go): 1 MiB each for Codex frames and command start messages.
- [Egress notifications](../egress/internal/history/changes.go): 7,000 bytes to stay under PostgreSQL’s limit.
- [Environment controller](../controlplane/environments/lifecycle/policy.go): 5 lifecycle patch attempts, host resource batches of 100 and 4 MiB Prometheus replies.
- [Action discovery](../action_service/internal/linkage/refresh.go): 1 MiB metadata. [MCP client documents](../mcp_edge/internal/authserver/clients.go): 5 KiB.
- [Sampler](../sampler/internal/codemode/session.go): 64 MiB Code Mode frames and store batches of 256.
- [History](../history_service/internal/storage/): 4 MiB body reads, 256 KiB view body budget ceiling and 200 entries per evidence, summary or thread entity page.
- [App](../app/internal/httpapi/sessions/spec.go): 65,536 characters per setup script and 1 MiB per trace payload.
