# Egress credential definition cutover

This runbook is for the operator-reviewed staging change. The implementation and tests do not
modify staging. The prerequisite is the
[Kubernetes account cutover](../../../cluster/k8s/agentplane-staging/kubernetes-account-cutover.md):
account and grant parity, successful proxy checks after native intent cleanup, and Flux health.
The egress decision history and EgressReady work are separate.

## Inventory and ownership

PostgreSQL is the authority for definitions. PolicyService publishes a definition's name, source
reference and presentation to the egress proxy over its existing SVID connection. Definition
reads for management and CRUD require the policy manager's SVID. Crossplane uses the same CRUD as
any authorized manager: creation is idempotent per caller and key, and update and deletion fence
the object's UID. A managed declaration does not adopt a record owned by another declaration
or created directly through the API. No secret value is part of an API message or database row.
Kubernetes Secrets, their ESO or token-generator upstreams, and the proxy's local API bearer stay
where they are.

The base staging chart has 26 static definitions, from these authoring sites:

| Authoring site                                  | Definition names at the cutover base                                                                                                                                                                                                                                                                                |
| ----------------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `agentplane/egress.py`                          | `github-pat`, `buildbuddy`, `ollama`, `litellm-cheap-experiments`                                                                                                                                                                                                                                                   |
| `agentplane/kubernetes_accounts.py` via staging | `k8s-account-shared-diagnostics`, `k8s-account-public-coder`, `k8s-account-finance-agent`, `k8s-account-haku`, `k8s-account-claude-ai`, `k8s-account-haku-agent`                                                                                                                                                    |
| `agentplane/egress_staging_credentials.py`      | `gaffer-private-archive`, `forgejo-haku`, `finance-agent-agentplane`, `finance-agent-haku`, `google-readonly`, `grocy-sf-readonly`, `home-assistant-readonly`, `activitywatch-read`, `aiquota-read`, `clickhouse-aiquota-history-credentials`, `quest-scheduler-read`, `thrive-read`, `haku-mailbox`, `plaid-pgweb` |
| `public_coder/egress.py`                        | `public-coder-clickhouse`, `public-coder-matrix`, `brave-search`                                                                                                                                                                                                                                                    |

Names, descriptions, presentation fields, references, account namespace and matching policy
continue unchanged. Match live declarations against the generated replacement and inventory
anything outside Git. Snapshot only definition metadata/spec and account intent/status;
never export Secret objects or enable HTTP/CLI debug traces. Preserve any operator-authored
definition by explicitly assigning it an owner and re-declaring it through either GitOps or
the API. Resolve differences and collisions before cutover.

A dynamic account derives `k8s-account-<account-name>` for both its definition and its policy
set. The controller creates the native ServiceAccount first, then commits the derived pair
together if the account incarnation and generation still match and it is live. This is
independent of the actual Kubernetes role grant. An owner mismatch on either object is an
error, including an unowned record or a record for a previous account incarnation. Never fix
a collision by copying ownership metadata. Compare static names, API-created names and live
account-derived names and resolve by correcting the intended owner, or by separately approved
removal of the foreign record. On expiry or deletion the same database transaction that marks
the account for removal revokes the owned pair. Target cleanup retries separately and keeps
its pending status until confirmed. It cannot delete a foreign definition or policy set.

## Switch authorities

1. Plan a maintenance window: old proxies and the new binaries cannot be mixed while authority
   changes. Confirm the published provider, controller and egress images match the reviewed
   changes, and the provider package can expose
   `egresscredentials.agentplane.m.allegedly.works`. Keep the old manifests/images and
   definition-only inventory for rollback. Record current replica counts and Flux revision.
2. Suspend the Flux reconcilers that would apply old definitions or restore old deployments.
   Stop normal definition mutations and pause provisioning; drain/stop the legacy proxy
   replicas and stop all old Policy Controller workers. Ensure legacy definition mutation
   (including by direct Kubernetes publishers) is frozen before enabling database authors.
   Do not remove the legacy CRD or its objects at this point. Disable prune for the transition
   or keep the legacy objects in a separately held inventory.
3. Run the upgraded Policy Controller and let its built-in migration apply. Start the upgraded
   provider, confirm managed-kind discovery and let the converted declarations reconcile through
   PolicyService. Resume account reconciliation with the upgraded controller; live managed
   accounts regenerate their derived definitions from existing PostgreSQL intent, without
   adopting or copying legacy native objects. Apply any reviewed API-authored definitions once.
   The native definitions are frozen rollback data; no upgraded component reads or writes them.
4. Before returning traffic, confirm every expected managed declaration reconciled and acquired
   its record UID, every expected account is ready, and no name or ownership conflict remains.
   Compare the definition metadata/spec and policy references to the frozen inventory, with the
   expected exceptions recorded. Start only the upgraded proxies and check readiness on each
   instance. A missing definition makes a matching credential rule fail closed; a failed
   definition stream makes the proxy unready.
5. From authorized workloads, use the placeholder through the real proxy. Assert status and
   minimal identity/authorization facts. Exercise a scoped upstream API call with the static
   bearer, Basic and JSON presentations in use, a managed-account API operation it is granted,
   and a forbidden operation outside that grant. Check a revoked or expired disposable managed
   account cannot exercise the grant and disappears from proxy Rules. Also check an unauthorized
   workload and a mismatched host/path. Record statuses, proxy reason and impersonated account
   (when present); do not print request headers, response credentials, Secret data, or full
   payloads. Crossplane Ready and a rendered Rules entry are useful checks but do not prove the
   upstream accepted the credential. Repeat against every proxy replica.
6. Resume Flux on the upgraded revision and verify provider, chart and workloads report Ready
   on that revision and no old pods or legacy writers remain. Recheck actual access after Flux.
   Only after documented parity, the proxy checks and the agreed rollback window, remove
   legacy CRD declarations and retire the legacy objects and CRD under separately approved
   maintenance. The CRD Kustomization disables pruning: confirm Kubernetes discovery no longer
   serves `egresscredentials.agentplane.allegedly.works` while the Crossplane kind stays served.
   Keep the retirement gate if any other installation still needs the legacy kind.

To roll back before retirement, fence new writers first, drain the upgraded proxies, stop the
new account worker and pause managed declaration reconciliation. Reconcile any approved changes
after the original freeze against the inventory, then restore the legacy controller and
manifests, thaw only legacy writers, and verify actual access. Retain the PostgreSQL data and
receipts for review. Do not run both writer generations or downgrade the schema as a rollback
shortcut.
