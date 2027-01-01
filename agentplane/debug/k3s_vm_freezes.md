# K3s test VMs stop for 10 to 20 seconds

Open. The cause is not known. `//agentplane/system_tests/...` Pod suites fail once and then pass on Bazel's retry.

## What happens

Everything in the test's virtual machine stops for 10 to 20 seconds. The Policy controller then cannot renew its
leader lease within its 10 s deadline and exits with `leader election lost`. It is a single replica that also serves
`PolicyService`, so other services lose their caller checks until it is back. Tests report that as different errors:
connection refused, `Identity claims are unavailable`, `workload authentication unavailable`, a closed handshake, or an
API timeout.

`k3s-restarts.txt` in the test outputs lists the exit. It shows that exit in all eleven retried failures from 25 to
31 December 2026. Eight of them were on 31 December. Ten ran in BuildBuddy's VMs and one, `test_vm`, on another host, so
that one may have a different cause.

## What was measured

Five of those failures were compared with the 500 ms CPU timeline that BuildBuddy records outside the VM:
[e088e31a](https://app.buildbuddy.io/invocation/e088e31a-78dc-5a8d-98f5-c31e62119b3f), [21727e52](https://app.buildbuddy.io/invocation/21727e52-9a1f-51d6-a8fa-9a118ce4a965),
[91264972](https://app.buildbuddy.io/invocation/91264972-53f7-51bb-8eb1-e44ae76e0144), [76856bf6](https://app.buildbuddy.io/invocation/76856bf6-458f-5198-8f9f-4ad15c78bfd3) and
[25960195](https://app.buildbuddy.io/invocation/25960195-b12b-5a6b-b29e-9124bc5413ff).

- Inside the VM, no process produced a trace span for 10 to 18 s. Kubelet housekeeping took up to 15.5 s.
- The VM's timer ticks fell from about 680 to 320 a second, then ran at twice the usual rate until they caught up. This
  was read in e088e31a.
- Outside the VM, 5 to 6.5 of its 7 CPUs were fully busy for 12 to 19.5 s at exactly that time. In passing runs the
  longest such stretch is mostly 3 to 6 s, and sometimes 8 to 11 s.
- CPU steal was 2 to 3 % and there was no I/O wait, so the host did not starve the VM and the disk did not block it.
- All five ran on VMs resumed from a snapshot, on different hosts. The guest kernel did not change that week.

Nothing recorded in those runs says what the CPUs were doing.

## Two shorter stalls with kernel messages

`kernel.log` was added to the Pod suites and `test_pod` was run 16 times in
[258e29b0](https://app.buildbuddy.io/invocation/258e29b0-486c-45d7-af61-b46e55e75cfe). All runs passed, but two had the
same busy stretch outside the VM, and both logged a stall inside it:

- Run 6, 13:02:27 to 13:02:40 UTC: one timer interrupt took 454 ms, and two clock reads in the same kernel function were
  1.35 s apart.
- Run 16, 13:05:25 to 13:05:35 UTC: two such clock reads were 1.82 s apart. 1.5 s later the RCU detector reported that
  its thread had been runnable for 3 s without running. The CPU it was on was at the first instruction of the timer
  interrupt.

Code inside the VM cannot take that long between those points. So the virtual CPUs were not running guest code, while
the host charged the VM for nearly all of its CPU time. The VM's memory use did not grow during either stretch. This
points to the hypervisor or host kernel, not to K3s or the tests. It is not proven for the longer freezes.

An earlier failure on 17 November 2026
([a84602b7](https://app.buildbuddy.io/invocation/a84602b7-5c38-58f5-840c-ddacc57ee234)) looks the same: a resumed VM,
SQLite statements of 1.2 to 1.9 s, kubelet housekeeping of 11.6 s, and two controllers that lost their leases.

## Next evidence

- `kernel.log` of the next failure of this kind. The kernel prints the stack of a CPU that makes no progress for 3 to
  4 s. The first line of the file pairs the wall clock with the kernel's clock, so the messages can be matched to the
  exit in `k3s-restarts.txt`.
- A profile of the host during such a stretch. Only BuildBuddy can take one on its executors.

A longer lease or test limit would hide the freeze and is not supported by this evidence.
