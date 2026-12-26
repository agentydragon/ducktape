# How closely did the KVM signals track observed demand?

[Issue #15568](https://github.com/agentydragon/ducktape/issues/15568) describes two distinct errors.
The same execution may have several reservations, including after claim. Some genuine waits may
also be invisible at the workers. This check compares both with an independent historical reference.

Run `python3 fidelity.py "$week"` from this directory after collecting the week. It needs the
same cluster access on first run. It saves the Prometheus expressions and sampled outputs in
`targets.json` and reuses that file for offline runs. Use a new directory for a new comparison.
The script evaluates the installed KEDA demand expression and both shadow **expressions** at
identical timestamps. Before the pair rule is installed it doubles only the single rule's increment.
Recording and scraping introduce delays, so these values can differ from a recorded target.
The paired target must equal the single target or exceed it by one. If a capture violates this
relation, repeat collection of the raw expressions together before interpreting the difference.

## Execution reference

For 2026-12-19 05:18 through 2026-12-26 05:18 UTC, we found 1,218 distinct execution IDs
with ordered timestamps in the pool, including probes. At each minute count execution IDs from
queue entry until worker start as waiting and from worker start until worker completion as busy.
The reference target is their sum bounded to 2–8, since each worker runs one action.

The execution search covers visible records updated in the window. It can miss cancelled,
undispatched, still-running and inaccessible work. Worker start approximates claim and includes
some dispatch delay. Pinning and placement can also prevent a new worker from helping. These are
agreement checks against observed intervals. Confirm real scheduler errors with claim data.

## Reservation signal

Of 9,781 aligned target samples, 9,730 had a reservation sample. The other 51 stay unknown.

| At the sample               | Observed wait | No observed wait |
| --------------------------- | ------------: | ---------------: |
| Positive local reservations |           268 |            2,021 |
| Zero local reservations     |            21 |            7,420 |

In 1,399 of the 2,289 positive samples no visible queue interval even intersected a minute
on either side. Restricting to the 7,804 samples with complete assigned-CPU reporting and
agreement on the busy count still leaves 581 of 823 positives with that discrepancy.
Busy agreement filters out many transitions and should only serve as a sensitivity check.

## Recommendation error

These are sums of positive and negative target errors over the one-minute grid, before HPA
stabilization and rate limits. All candidates see the actual pool's history, including its
booting workers and previous scale-ups. The counts cannot predict VM-hour or latency changes
under a different policy.

| Raw expression bounded to 2–8 | Excess worker-minutes | Missing worker-minutes | Proposed growth when demand exceeded desired |
| ----------------------------- | --------------------: | ---------------------: | -------------------------------------------: |
| KEDA input                    |                 6,849 |                     64 |                                          5/7 |
| Single                        |                 9,395 |                     39 |                                          0/7 |
| Pair                          |                 9,402 |                     39 |                                          0/7 |

The two shadows differed at just seven samples. None showed a visible wait. Both rules
hold the pool at its current size when there are reservations and idle capacity, or when
coverage is incomplete. That can preserve excess capacity. The comparison against **desired**
in the [previous replay](../../../../cluster/debug/buildbuddy_kvm_autoscaling_shadow/README.md)
asks a different question because desired already includes HPA hysteresis.

Reading the execution reference 30 seconds earlier to allow for scraping leaves five growth opportunities
and missing worker-minutes of 18, 20 and 20. At 60 seconds no growth opportunities remain.
This week gives very little evidence about the best step size. Compare both rules at burst onset
on a finer grid and seek the count of eligible unclaimed execution IDs from the scheduler.
Keep queue tails and host RAM-hours alongside these errors, especially under saturation.
