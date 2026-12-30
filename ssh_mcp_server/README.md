# SSH MCP server

[Agentplane Action Service](../agentplane/action_service/README.md) authorizes
each call, including the full command. [SSH MCP](server.py) handles transport
and key selection. The [cluster deployment](../cluster/cdk8s/ssh_mcp/README.md)
shares its ESO bearer only with staging. Internal `/mcp` requires
`Authorization: Bearer <SSH_MCP_BEARER_TOKEN>`.

- `list_targets` reports local file availability per `(host, user)`.
  Missing `known_hosts` disables all targets. A missing or unreadable identity
  disables its target. Entries stay listed with error details. Availability
  does not verify connectivity or key validity.
- `exec` sends one non-interactive SSH request. Paramiko requires reviewed
  host keys, disables agent/key discovery and requests no PTY. Optional
  `timeout_seconds` cannot exceed the server limit. Check exit code and
  separate stdout/stderr truncation flags.
- **`execution_unknown`** means the command may have started before timeout
  or disconnect. Check remote effects before retrying.
  [Durable processes](plans/durable_processes.md) are deferred.

## Configuration

`SSH_MCP_CONFIG_FILE` points to [settings YAML](settings.py). Mount private
keys as files. Duplicate host/user pairs are invalid, even on different ports.
[Cluster roster and mount paths](../cluster/cdk8s/ssh_mcp/config.py)

```yaml
known_hosts_file: /etc/ssh-mcp/known_hosts
command_timeout_seconds: 300
connect_timeout_seconds: 10
output_limit_bytes: 65536
max_concurrent_executions: 4
targets:
  - host: host.example
    user: operator
    identity_file: /etc/ssh-mcp/keys/host-operator
```
