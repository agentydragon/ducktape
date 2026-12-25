# NixOS KVM worker qualification

Qualify a candidate in a disposable one-member pool in `buildbuddy-executor`.
[render.py](render.py) reads the [production worker manifest](../../../../../cluster/k8s/buildbuddy-kvm-worker/buildbuddy-kvm-worker.k8s.yaml)
from this checkout. The canary inherits its VM template, guest config, K3s registry mirrors,
pull secret and executor readiness probe. Pass `--executor-config` to override the executor
settings. The renderer requires an image digest and runtime API-key substitution.

The canary stays outside GitOps. Review the rendered resources before applying them.

- The pool starts at zero. Its VM and [network resources](canary.yaml) use
  `app.kubernetes.io/name: buildbuddy-kvm-worker-nixos-spike`. The production metrics
  Service selects `app.kubernetes.io/part-of: buildbuddy-kvm-worker` and KEDA matches
  `buildbuddy-kvm-worker-[0-9]+`. The guest registers in `kvm-vm-nixos-spike`.
- The VM runs in `hil` with a fresh 80 GiB SSD work disk at `/buildbuddy`. The
  canary's DataVolume name keeps its PVC separate from production's `work-<index>`.
- KubeVirt pulls the private containerDisk with `ducktape-images-gitlab`, the
  read-only Secret reflected by `tf/gitops/gitlab`. The guest reads its ConfigMap
  and `buildbuddy-api-key` from read-only disks. [Guest and disk details](../nixos_worker/README.md)

The [qualification results](results.md) include the original seven-case run,
the corrected production candidate's retained-disk transition, and in-flight
drain checks. The Linux 6.12 LTS selection is required by the K3s fixture's
legacy iptables support.

From the repo root, set `digest` to the 64 hex digits of the published candidate digest.

```bash
scratch=${TMPDIR:-/tmp}/agents/$(date +%Y_%m_%d)/nixos-kvm-worker-spike
mkdir -p "$scratch"
image=registry-gitlab.allegedly.works/agentydragon/ducktape/buildbuddy-kvm-worker-spike@sha256:${digest:?Set the candidate digest}
bb run //devinfra/buildbuddy/kvm/x/nixos_worker_qualification:render -- \
  --image "$image" \
  --output "$scratch/canary.k8s.yaml"
cat "$scratch/canary.k8s.yaml"
```

After reviewing the candidate, check that the reflected pull Secret exists before scaling up.

```bash
kubectl apply -f "$scratch/canary.k8s.yaml" &&
  kubectl wait -n buildbuddy-executor --for=create secret/ducktape-images-gitlab --timeout=2m &&
  kubectl scale -n buildbuddy-executor vmpool/buildbuddy-kvm-worker-nixos-spike --replicas=1
kubectl wait -n buildbuddy-executor --for=jsonpath='{.status.replicas}'=1 \
  vmpool/buildbuddy-kvm-worker-nixos-spike --timeout=1m
kubectl wait -n buildbuddy-executor --for=jsonpath='{.status.ready}'=true \
  vm -l app.kubernetes.io/name=buildbuddy-kvm-worker-nixos-spike --timeout=15m
```

Before the tests, inspect the VM/VMI and its launcher events. In the guest,
verify `/buildbuddy` is mounted and Docker and the executor are active. Check
the boot journal for ordering cycles and discarded start jobs; `systemctl
--failed` alone does not report jobs removed to break a cycle. Check the
`/readyz` response from the executor with the required header and the
`registered_to_scheduler` metric if the canary metrics Service is scraped.
The real action scheduling check is the smoke test below: it must run on the
new pool and report a KVM API version of 12 plus VM/vCPU creation.

```bash
kubectl get vmpool,vm,vmi,pod -n buildbuddy-executor \
  -l app.kubernetes.io/name=buildbuddy-kvm-worker-nixos-spike -o wide
bbr test //devinfra/buildbuddy/kvm:kvm_vm_nixos_spike_test --nocache_test_results
bbr test //agentplane/system_tests/suites:test_firecracker_nixos_spike --nocache_test_results
bbr test //agentplane/system_tests/x/vm_kvm:test_vm_nixos_spike --nocache_test_results
```

The three manual targets run the production KVM smoke, cold Firecracker and VM
recipes with `test.Pool=kvm-vm-nixos-spike`. Keep each BuildBuddy invocation URL and target
result with the candidate digest. A locally successful build does not prove
guest boot, BuildBuddy registration, nested KVM, or the real harnesses.

For a drain probe, start the VM system test and wait until its action is running
on the canary. Then scale **this canary pool only** to zero and observe the
test invocation, executor shutdown logs, VM/VMI termination, and work-disk
cleanup. The VM's 87,000-second termination grace and the executor's
`max_shutdown_duration` should allow the owned action to finish; record
whether it actually does. Do not infer graceful drain from an idle shutdown.

```bash
kubectl scale -n buildbuddy-executor vmpool/buildbuddy-kvm-worker-nixos-spike --replicas=0
kubectl get vmpool,vm,vmi,pvc -n buildbuddy-executor
kubectl delete -f "$scratch/canary.k8s.yaml"
```

Confirm no canary VM, VMI, or PVC remains after cleanup. The candidate image
is published by the repository's `nix-images` workflow using its managed
GitLab credential; this experiment does not create registry credentials.
