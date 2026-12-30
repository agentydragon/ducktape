# Home switch

[Tofu-controller](../../../cluster/cdk8s/monitoring/home_switch.py) plans the
MikroTik CRS310-8G+2S+ (`192.168.1.100`, RouterOS 7) every 15 minutes on
OptiPlex or wyrm2 (zones `home-lan`, `atlas`). Every apply needs human approval.

## Approving a plan

Check `flux-system/home-switch` when `monitoring-home-switch` waits for approval.
The pending ID names an [artifact](https://github.com/agentydragon/ducktape/blob/rendered/cluster/k8s/home-switch/home-switch.k8s.yaml)
revision. The readable ConfigMap can outlive that plan. Start with the pending ID.

```bash
plan=$(kubectl -n flux-system get terraform home-switch -o jsonpath='{.status.plan.pending}')
if [[ -n "$plan" ]]; then
  printf 'Review %s\n' "$plan"
  kubectl -n flux-system get configmap tfplan-default-home-switch -o jsonpath='{.data.tfplan}'
fi
```

Only after reviewing the full plan, in the **same shell**, approve that ID.
If the test fails or the plan changes, start review over. The generator leaves
`approvePlan` unset for this live patch.

```bash
if [[ -n "$plan" ]]; then
  kubectl -n flux-system patch terraform home-switch --field-manager=home-switch-approval \
    --type=json --patch="$(jq -cn --arg id "$plan" '[
      {op:"test",path:"/status/plan/pending",value:$id},
      {op:"add",path:"/spec/approvePlan",value:$id}
    ]')"
fi
```

To replan early, set `reconcile.fluxcd.io/requestedAt` on the Terraform to a fresh timestamp.

## Access and recovery

[RouterOS configuration](main.tf) limits management to the LAN and disables
plaintext `api`, `ftp`, `telnet` and `www`. `monitoring` Secrets control API access.

- `home-switch-tofu-password` — full-access `tofu`, rotated by [bootstrap.sh](bootstrap.sh).
- `home-switch-monitoring` — ESO-generated password for the exporter’s read-only API user.
- `home-switch-tls` — cert-manager certificate from `cluster-internal-ca` for
  `192.168.1.100`. The runner verifies `api-ssl` with the mounted CA bundle.
  Approve each renewal before the installed certificate expires (normally 30 days).
  Keep one matching certificate. Overlap can break TLS even on services naming
  the new key. Bootstrap removes obsolete `home-switch-*` certificates if apply stalls.

The passwordless `agentplane` user has broad SSH configuration rights, excluding
user management and other logins. Tofu installs `ssh_keys/home-switch-agentplane.pub`.
Only the [SSH MCP backend](../../../cluster/cdk8s/ssh_mcp/README.md) mounts the
private key from `cluster/cdk8s/ssh_mcp/keys-agentplane.sops.yaml`. Staging
requires human approval per command.

## Bootstrap (new switch, or after a factory reset)

From a home-LAN checkout with cluster access and direnv loaded, run
`tf/gitops/home-switch/bootstrap.sh [admin-user] [switch-address]`. SSH prompts
for the admin password (sticker after factory reset). This installs the initial
TLS certificate and **rotates the tofu password on every run**.

Commit and merge `cluster/cdk8s/monitoring/tofu-password.sops.yaml`. Wait for
Flux to update the Secret before [approving the plan](#approving-a-plan).
The old credentials can no longer authenticate.

## Ports and diagnostics

- [Port labels](ports.tf) select existing interfaces by `factory_name` without
  import or rename. Verify moves via `/interface/bridge/host` and endpoint MAC
  before changing comments (`mktxp_interface_comment_info`). Leave unidentified
  and disconnected ports unlabeled.
- For [#9604](https://github.com/agentydragon/ducktape/issues/9604), `ether1`
  advertises only `1G-baseT-full` with autonegotiation. To compare the replacement
  cable at 2.5G, explicitly restore the original `advertise` string below.
  Omitting it preserves the switch’s current setting.

```text
10M-baseT-half,10M-baseT-full,100M-baseT-half,100M-baseT-full,1G-baseT-full,2.5G-baseT
```

Use independent OptiPlex and wyrm2 pings on **Home network overview**.
Before restoring Netwatch, exporter collection and panels, resolve
[#27971](https://github.com/agentydragon/ducktape/issues/27971) and pass the
[receiver tests](../../../cluster/debug/home_netwatch_checksums.md#retest-on-an-isolated-switch)
with one and two probes. For backfill, the switch keeps 10k lines in RAM
and 5 × 10k on flash. BSD syslog also goes to `alloy-syslog` on OptiPlex
(`192.168.1.10:514`, UDP).

## Crossplane migration

[provider-routeros v0.28.0](https://github.com/sindrip/provider-routeros/tree/v0.28.0)
passed server-side CRD dry run for nine resource kinds on 2026-11-10.
Before replacing tofu-controller:

- Support Secret-backed certificate import.
  [`keyFileContent`](https://github.com/sindrip/provider-routeros/blob/v0.28.0/apis/namespaced/system/v1alpha1/zz_certificate_types.go)
  stores plaintext in the managed resource.
- Preserve approval, single-writer ownership and TLS through renewal.
  Test adoption and recovery for logging rules, actions and SSH keys with changing IDs.
- Account for all 508 definitions under activate-all. Test home-LAN placement,
  `apis://` and cluster CA trust on disposable RouterOS first.
