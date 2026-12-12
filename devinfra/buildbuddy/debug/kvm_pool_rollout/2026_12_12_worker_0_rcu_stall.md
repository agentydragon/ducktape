# BuildBuddy worker 0 stalled inside wyrm2

On 2026-12-10 at 15:09:21 UTC, KubeVirt marked `buildbuddy-kvm-worker-0`
unready. Its last guest console lines included these warnings at guest uptime
20,751.786502 seconds.

```text
rcu: rcu_preempt kthread timer wakeup didn't happen for 20750 jiffies! g1376777 f0x0 RCU_GP_WAIT_FQS(5) ->state=0x402
rcu: Possible timer handling issue on cpu=0 timer-softirq=376078
rcu: rcu_preempt kthread starved for 20753 jiffies! g1376777 f0x0 RCU_GP_WAIT_FQS(5) ->state=0x402 ->cpu=0
```

The warning came from the worker VM's kernel. Its launcher was
`buildbuddy-executor/virt-launcher-buildbuddy-kvm-worker-0-fg6jl`, VMI UID
`fb48cfc5-71e2-4c89-8007-c0ee6972438e`. Worker 2 on the same node was
healthy when checked on December 12. Worker 4 had a separate disk placement
failure. With two of six workers missing, the [autoscaler held at six](https://github.com/agentydragon/ducktape/pull/23700)
despite queued work.

## Comparison with March

[Atlas hosts wyrm2 as a Proxmox VM](../../../../cluster/docs/piraeus.md).
The [March stalls](../../../../debug/kernel_6_18_amd_kvm_stall.md) affected
direct guests of Atlas. Here, wyrm2 itself hosted the affected KubeVirt guest.
On December 12 both hosts had been up since December 5.

| KVM host | Running kernel | `/sys/module/kvm/parameters/halt_poll_ns` | `clearcpuid=510` on kernel command line |
| -------- | -------------- | ----------------------------------------- | --------------------------------------- |
| Atlas    | 7.0.14-17-pve  | 0                                         | yes                                     |
| wyrm2    | 6.18.66        | 200000                                    | no                                      |

The shared physical host and RCU symptoms warrant comparison. The surviving
excerpt lacks the March guest's `pv_native_safe_halt` stack evidence. The
different polling settings alone cannot establish a common cause.

## Recovery and next capture

On December 12, worker 0 ignored repeated graceful shutdown requests. We
powered off its libvirt domain during VM deletion. Both replacement workers
registered on wyrm2, restoring six registered executors by 10:17 UTC.

On recurrence, save the full `guest-console-log` with timestamps before
deletion, including any NMI backtraces. Correlate those timestamps with
vCPU scheduling delays and kernel logs on both wyrm2 and Atlas.
