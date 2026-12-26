# Agentplane OIDC connectivity

Use the failure stage to select the investigation.

- **TLS reset after two seconds on the caller's node.** See the
  [Cilium socket collision and canary](local_gateway_tls_rca.md).
  Verify source preservation in the running agent's `build-config`.
  [Values and rollout](../../docs/network.md#apply-and-roll-agents)
- **TLS succeeds, Envoy returns 403.** Check
  [egress to the selected backend](../../docs/cilium_network_policy.md#egress-through-a-local-gateway)
  (#6007, #6012). A remote Gateway can mask missing local permissions.
- **Browser `reportAllChanges/startTime` exception.** No matching symbol
  was found in the app or dependency manifests during the 2026-09-11
  investigation. Capture the VM225 script source before attributing it to
  the app or an extension. Its relationship to the `/push/config` 403s
  remains unknown.

## Coverage limits

The September rollout verified every `hil-ovh` agent. Offline roaming nodes
held both DaemonSet update slots. The investigation did not verify later
restarts on wyrm2 or optiplex. The all-node Gateway selector reserves host
ports 80 and 443. Beyond OVH only wyrm2's local Service backend was checked.
