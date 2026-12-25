# Retire a CRD operator

Use this runbook for a GitOps-managed operator whose custom resources, storage, finalizers, or
admission webhooks outlive its controller. Removing the Deployment or suspending Flux is not
an uninstall: the Helm release and its hooks still need to finish.

## 1. Drain consumers and custom resources

- Migrate or explicitly accept loss of every PVC using the operator's StorageClass.
- Find every custom resource and dependent workload. Migrate or delete them while the
  controller is running; wait for its cleanup and finalizers to finish. Preserve their data
  or accept its loss explicitly.
- Check whether another release or workload uses the operator's CRDs or webhooks. A CRD is
  cluster-scoped and may serve other namespaces.
- Inspect each CRD's `spec.conversion.strategy` and
  `spec.conversion.webhook.clientConfig`. If the strategy is `Webhook`, keep its endpoint
  available until its custom resources are removed or no longer need conversion. The API
  server can call it for reads, writes, and deletes; a failure can block them. This is
  separate from the admission webhooks below. See
  [Kubernetes CRD versioning](https://kubernetes.io/docs/tasks/extend-kubernetes/custom-resources/custom-resource-definition-versioning/).

## 2. Prepare admission and chart-specific cleanup

Before removing the controller, inspect every validating and mutating webhook it owns. Do
not leave a webhook with `failurePolicy: Fail` registered after its endpoint goes away: keep
the endpoint up until Helm removes the webhook configuration, or set that entry to `Ignore`
while the controller is still available. This bypasses that webhook's validation. Apply the
patch only to the owned `webhooks[index]`; the example changes index `0`:

```bash
kubectl patch validatingwebhookconfiguration <name> --type=json \
  -p='[{"op":"add","path":"/webhooks/0/failurePolicy","value":"Ignore"}]'
```

Check the current chart documentation and release hooks for any retirement confirmation or
cleanup step. Complete it before pruning the HelmRelease.

## 3. Uninstall through GitOps

Remove the HelmRelease manifest from Git and let Flux prune the release. Helm uninstall
removes release-managed resources and runs chart deletion hooks; deleting the Deployment by
hand bypasses that lifecycle.

Do not prune the operator and its custom resources in the same change when those resources
need its controller to finalize. A hook or deletion can stall after its controller is gone;
restore the controller and let it finish cleanup where possible. If deletion remains stuck,
check the resource's `metadata.finalizers` and the controller's cleanup state. Remove a
finalizer only after its cleanup completed or remaining external cleanup is understood and
accepted; it can orphan resources. Never patch a namespace's own `spec.finalizers` through
`/finalize`, which can orphan its contents in etcd. For a stuck namespace, inspect
`.status.conditions` for `NamespaceContentRemaining` and `NamespaceFinalizersRemaining`.
This sequence stalled deletion of `openshell-system` when an `OpenShellProvider` kept its
`provider-cleanup` finalizer after its controller was removed (#3607).

## 4. Remove only verified leftovers

Helm does not delete CRDs installed from a chart's `crds/` directory. Deleting a CRD deletes
its custom resources across the cluster. First prove there are no instances or consumers,
then delete only the verified CRD. See [Helm's CRD lifecycle](https://helm.sh/docs/chart_best_practices/custom_resource_definitions/).

Helm normally removes webhook configurations included in the release manifest. Check for
leftovers after uninstall; remove one only after confirming the retired operator owned it
and no other release uses it.

## Emergency unblock

If an orphaned webhook rejects unrelated requests with
`failed calling webhook "<name>": … connect: operation not permitted`, set each affected
webhook entry's `failurePolicy` to `Ignore`. The example changes only entry `0`; repeat for
other owned entries:

```bash
kubectl patch validatingwebhookconfiguration <name> --type=json \
  -p='[{"op":"add","path":"/webhooks/0/failurePolicy","value":"Ignore"}]'
kubectl patch mutatingwebhookconfiguration <name> --type=json \
  -p='[{"op":"add","path":"/webhooks/0/failurePolicy","value":"Ignore"}]'
```

This bypasses the webhook's validation. Then complete the normal uninstall and remove only
verified orphaned webhook configurations. If a configuration must remain, restore its
backend before restoring `failurePolicy: Fail`.

## Verify the retirement

Check for residual CRDs, webhook configurations, cluster roles and bindings, PVs/PVCs, and
the operator namespace. Explain or remove every operator-owned leftover before considering
retirement complete.
