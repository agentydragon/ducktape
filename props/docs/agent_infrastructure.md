# Agent infrastructure

`props/deploy/flux-kustomization.yaml` is suspended. This page describes the
manifest topology for a deliberate revival, not a live Props deployment.

## Runtime topology

When enabled, the backend is the control plane: it starts agent Pods, serves
dashboard and run APIs, and runs `GraderSupervisor`. Agents use separate data
plane services:

- `props-llm-proxy` routes supported API shapes, enforces model and budget
  limits, and records requests in PostgreSQL.
- `props-registry-proxy` enforces OCI access and records pushed image digests as
  agent definitions. Forgejo is the intended upstream; see [revival prerequisites](../README.md#cluster-deployment)
  for its retired tenant content and credential wiring.
- CNPG PostgreSQL stores run state, RLS policy, model metadata and grading work.

`K8sExecutor` starts one bare Pod per run with `restartPolicy: Never` and no
service-account token. The backend creates its Postgres role before launch.
Snapshot grader Pods are adopted across backend restarts; reconciliation removes
duplicates, orphaned Pods, terminal Pods and Pods on the wrong image. Container
logs go to Loki; LLM transcripts remain in `llm_requests`.

## Images and registry access

Agent images are Bazel OCI images. The host resolves a tag to a digest and stores
that digest on the run. Critic-dev agents can layer and push custom critic images
by digest; admins and evaluators can also move tags.

| Caller                 | Read | Push by digest | Push by tag |
| ---------------------- | ---- | -------------- | ----------- |
| Admin or evaluator     | Yes  | Yes            | Yes         |
| Critic-dev agent       | Yes  | Yes            | No          |
| Critic or grader agent | No   | No             | No          |

Kubelet pulls use the `props-registry-pull` Secret generated from the CNPG
`props-db-app` credentials. Registry routes and permissions are implemented in
[`props/registry_proxy/`](../registry_proxy/); image references and the built-in
tag are in [`oci_utils.py`](../core/oci_utils.py).

For local evaluation, Compose omits the registry proxy; the
[evaluation setup](evaluation_setup.md) supplies it as an override. Shared test
fixtures start the split services when a test needs proxy behavior
([testing guidance](../testing/AGENTS.md)).
