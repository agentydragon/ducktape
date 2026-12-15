# home-switch

Terraform for the home MikroTik CRS310-8G+2S+ switch (RouterOS 7, `192.168.1.100`): identity,
LAN-only management services with plaintext `api`, `ftp`, `telnet` and `www` disabled, a
read-only `monitoring` user for the RouterOS exporter, and bounded log history on the switch
(10k lines in RAM, 5 x 10k lines rotating on flash) for backfill after an outage, also
forwarded as BSD syslog over UDP to `alloy-syslog` on optiplex (`192.168.1.10:514`).

[`ports.tf`](ports.tf) labels verified physical connections with interface comments,
which mktxp exports as `mktxp_interface_comment_info`. Interfaces keep their factory
names. The provider's Ethernet resource selects an existing interface by
`factory_name` and updates it; no separate state import is needed. Confirm a moved
connection through `/interface/bridge/host` and the endpoint's MAC before updating
its label. Disconnected and unidentified ports have no managed label.

The gateway uplink, `ether1`, advertises only `1G-baseT-full`, with auto-negotiation
enabled, for the sustained loss comparison in [#9604](https://github.com/agentydragon/ducktape/issues/9604).
When comparing the replacement cable at the original speed, explicitly set
`ether1`'s `advertise` to the original value:

```text
10M-baseT-half,10M-baseT-full,100M-baseT-half,100M-baseT-full,1G-baseT-full,2.5G-baseT
```

Removing the attribute does not reset the switch: the provider preserves
unconfigured Ethernet properties.

`netwatch.tf` configures switch-originated ICMP probes to the AT&T gateway and
OptiPlex's fixed LAN address. Each runs a full 200-packet batch at 150 ms intervals
once per minute, independently of the Kubernetes smokeping probes. No scripts or
network configuration changes run on probe failure. mktxp scrapes Netwatch every
30 seconds; the Home network overview dashboard shows the latest batch's loss and
RTT, plus failed batches per hour. A failed batch is a threshold failure, not a
distinct outage episode: it uses a 5% loss threshold and one-second RTT thresholds.
Scrapes sample the latest reported batch; collection outages can leave gaps and
cannot reconstruct every batch's loss or RTT. The cumulative failed-test count
preserves the failure total across missed scrapes unless the probe resets.

tofu-controller plans it every 15 minutes, from a runner pod on either `optiplex` or `wyrm2`
(`topology.kubernetes.io/zone: home-lan` or `atlas`), but unlike the other `tf/gitops` modules applies only a
plan a person approves ([Approving a plan](#approving-a-plan)); the CR is generated in
`cluster/cdk8s/monitoring/home_switch.py`. RouterOS accounts:

- `monitoring/home-switch-tofu-password`: the full-access `tofu` user this module logs in as.
  `bootstrap.sh` generates it and writes it to `cluster/k8s/home-switch/tofu-password.sops.yaml`.
- `monitoring/home-switch-monitoring`: the read-only `monitoring` user this module manages, minted
  by ESO.
- The `agentplane` SSH user this module manages has no password; its public key comes from
  `ssh_keys/home-switch-agentplane.pub`.
  Its private key is stored separately in the SOPS-encrypted
  `cluster/k8s/ssh-mcp/keys-agentplane.sops.yaml`, mounted only in the SSH MCP backend.

The `agentplane` account is restricted to `lan_cidr`. Its custom group grants broad configuration
privileges over SSH while denying other login services and RouterOS user management. Agentplane's
staging SSH action still requires a person to approve each command.

cert-manager issues the switch's TLS certificate, `monitoring/home-switch-tls`, from the cluster CA
(`cluster-internal-ca`) for `IP:192.168.1.100`, so the Terraform verifies `api-ssl` against the CA
bundle mounted into its runner. `bootstrap.sh` installs it for the first reconcile; this module
serves it on `api-ssl` and `www-ssl`, and imports each renewal under a new name before deleting
the old one. cert-manager renews it 30 days before it expires, so approve the plan that installs a
renewal within that window. The switch must hold only that one certificate for its address
(`main.tf` says why); `bootstrap.sh` removes older ones.

## Crossplane migration

As of 2026-11-10, [provider-routeros v0.28.0](https://github.com/sindrip/provider-routeros/tree/v0.28.0)
has CRDs for all 10 RouterOS resource kinds this module uses. Those CRDs passed a Kubernetes
server-side dry run; the provider has not been tested against this switch. Before replacing
tofu-controller:

- Provide a Secret-backed certificate import. The provider's
  [`keyFileContent` field](https://github.com/sindrip/provider-routeros/blob/v0.28.0/apis/namespaced/system/v1alpha1/zz_certificate_types.go)
  is plain text in the managed resource, rather than a Secret reference.
- Preserve plan review and approval, and coordinate certificate renewal so overlapping
  certificates do not leave the switch's TLS broken.
- Test adoption and recovery for logging rules and actions, SSH keys, and Netwatch probes,
  which use RouterOS IDs that can change when objects are recreated. The two Netwatch probes
  share a comment, so it cannot uniquely identify them. Keep one writer per resource.
- Decide how to handle the provider's 508 managed resource definitions: the cluster's current
  Crossplane activation policy activates all managed types.
- Test the `apis://` TLS connection, cluster CA and home-LAN placement on a disposable
  RouterOS instance before handing over the switch.

## Bootstrap (new switch, or after a factory reset)

tofu-controller can't reach the switch until `api-ssl` serves a cluster-CA certificate and the
`tofu` user exists. From the repository on a home-LAN host with cluster access (wyrm2), as the
switch's admin (SSH asks for its password):

```bash
tf/gitops/home-switch/bootstrap.sh            # [admin-user] [switch-address]
git commit cluster/k8s/home-switch/tofu-password.sops.yaml -m "home-switch: rotate the tofu password"
```

Merge that commit and wait for Flux to reconcile the Secret. Until then, the cluster Secret may be
absent or still have the old password, so plans cannot authenticate. After it updates, approve the
next plan to apply the rest. Re-running the script rotates the password the same way. After a
factory reset the admin login is the one on the switch's sticker until you change it.

## Approving a plan

A plan with changes (drift, or a change merged here) leaves the `Terraform`, and so the
`monitoring-home-switch` Kustomization, not Ready, waiting on `spec.approvePlan` naming that plan:

```bash
kubectl get terraform --namespace flux-system home-switch   # READY False/Unknown: a plan is pending
kubectl get configmap --namespace flux-system tfplan-default-home-switch --output jsonpath='{.data.tfplan}'
plan=$(kubectl get terraform --namespace flux-system home-switch --output jsonpath='{.status.plan.pending}')
kubectl patch terraform --namespace flux-system home-switch --field-manager=home-switch-approval \
  --type merge --patch "{\"spec\":{\"approvePlan\":\"$plan\"}}"
```

The approval is a live patch rather than a commit: a plan's id names the `ducktape` revision it was
planned at, which every merge to `devel` moves, including the one that would approve it. The
generator leaves `approvePlan` unset, so Flux keeps the patch, and it approves only that one plan; if a merge replans in between,
repeat the plan lookup and patch commands.

To plan now instead of at the next interval:

```bash
kubectl annotate --overwrite --namespace flux-system terraform/home-switch reconcile.fluxcd.io/requestedAt="$(date +%s)"
```
