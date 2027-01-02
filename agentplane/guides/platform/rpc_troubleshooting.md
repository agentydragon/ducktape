# RPC routes and authentication

Use the configured CLI or direct tools as your Identity. If the CLI cannot find a service or a
service refuses authentication, check the configured route and how it authenticates. A route alone
does not grant access; check live policy before protected calls.

## Use direct tools without a shell

- If a `group__Method` tool is missing, that group is not exposed to this Session. Check the
  tools listed for this Session.
- If a call says "Direct RPC is unavailable. Refresh the tool list.", service reflection has
  not finished. Refresh the tool list and check again.
- For `PERMISSION_DENIED`, check `actions__GetActionPolicy` for Action policy and
  `egress_rules__GetRules` for egress grants. Tool discovery alone does not grant access.

## Check which CLI services are configured

Managed Pod and VM Environments set `AGENTPLANE_RPC_SERVICES` and supply the proxy and CA trust.
Use that configuration instead of copying endpoints from another Environment. For example, the
`actions` route serves the Action Service, `sessions` serves the Session Dispatcher (including CLI
notifications), `environments` serves Environment discovery and management, `egress_rules` reads
egress policy, and `docs` serves the guides. Names and availability can differ across deployments.
To print just the configured names:

```bash
printf '%s\n' "$AGENTPLANE_RPC_SERVICES" | jq -r '.services[].name'
```

`agentplane rpc SERVICE` takes one of those names. A typed command selects the single entry whose
`service` matches its full proto service name. If that entry is missing, the affected command exits
`2` before sending a request; other commands can still work. Direct History reads need both a
configured History route and backend access. Action-backed delegation uses the Action Service's
configured peers instead.

## Set up a custom route

In a custom Environment, set `AGENTPLANE_RPC_SERVICES` to the ProtoJSON of
`agentplane.cli.config.RpcServices`, using origins and full proto service names supplied by the
deployment:

```json
{
  "services": [
    {
      "name": "sessions",
      "service": "agentplane.runner_gateway.dispatcher.SessionDispatcherService",
      "url": "http://HOST:PORT"
    }
  ]
}
```

Use one entry per name. An origin uses `http` (default port 80) or `https` (443), with no credentials,
path, query or fragment. The CLI ignores unknown config fields. It adds no routes or authority and
keeps no state.

The gRPC client uses HTTP/2. It honors `HTTPS_PROXY` even for an `http` origin: it can carry
cleartext HTTP/2 through an HTTP CONNECT tunnel to the proxy. `NO_PROXY` excludes matching targets.
The managed Egress rules route uses the local sidecar platform listener instead of going through
the forward proxy. Use the deployment's configured CA trust for TLS.

## Diagnose an authentication or access refusal

- **Managed first-party RPCs:** The configured workload routes use the Environment's SPIFFE
  Verifiable Identity Document (SVID). Do not add a bearer credential to these routes. In
  particular, notifications authenticate to the Dispatcher with the Environment Runner SVID. The
  GitHub Observer HTTP listener is reserved for the signed GitHub webhook; it is not a CLI route.
- **Custom bearer routes:** If the service or its forwarder requires a bearer, configure it with
  `AGENTPLANE_<NAME>_CREDENTIAL` using the uppercased route name, for example
  `AGENTPLANE_SESSIONS_CREDENTIAL`. The CLI sends it as `authorization: Bearer <value>` gRPC
  metadata on each call. It does not provision that value. It has no flag to supply another
  credential, bypass the proxy or skip certificate verification. Check that the variable is set for
  the correct alias; do not print its value.
- **External egress credentials:** Run `agentplane egress rules` or read the live egress rules with
  the direct tools. Use the exact literal placeholder a matching rule grants, where that rule says
  to put it. The proxy substitutes credentials for approved destinations without exposing real
  tokens. See [Proxy credentials](/egress/credentials.md). A separately granted Kubernetes
  credential lets the proxy impersonate its named ServiceAccount for Kubernetes API requests.

`UNAUTHENTICATED` points to how the service or transport identified you; `PERMISSION_DENIED` can
mean your Identity lacks the requested access. `agentplane rpc actions GetActionPolicy '{}'` can
show which Identity Actions sees. An origin behind an egress proxy may also fail at CONNECT; check
the live rules and the refusal diagnostic before retrying. `AGENTPLANE_SESSION_ID` is a public inbox
address used by subscription commands and the default sender label for `notifications send`. It
does not authenticate you or choose your Identity. For subscription commands, an explicit
`--session ID` overrides it; the Dispatcher resolves the Session's placement.

## Inspect and invoke an RPC

- `agentplane rpc sessions` prints a `ServiceDescriptorProto` in ProtoJSON.
- `agentplane rpc sessions METHOD` prints the `MethodDescriptorProto` and the input and output
  `DescriptorProto` schemas under `method`, `input` and `output`.
- To inspect a referenced message or enum, use the field's `typeName`:
  `agentplane rpc sessions --type .agentplane.proto.SessionSpec`. The descriptor formats are
  defined in `google/protobuf/descriptor.proto`.
- Append a ProtoJSON request to call a unary method and print its full response. Use `'{}'` for an
  empty request, `@FILE` to read a file, or `-` to read stdin. The reflected command does not invoke
  streaming methods.

For the CLI configuration and credential contract, see the
[CLI specification](https://github.com/agentydragon/ducktape/blob/devel/agentplane/cli/SPEC.md#configuration-and-credentials).
