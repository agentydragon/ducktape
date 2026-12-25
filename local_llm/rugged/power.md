# Comparing laptop runs

Record AC or battery, power profile, temperature, GPU throttling, available
RAM, swap activity and full memory pressure. Keep a time series alongside
the measurements. The [December controls](runs/2026_12_23_coding/README.md#controls-and-interpretation)
explain the profile holds, power limits and stop conditions.

- Use the same source and profile for each pair. Repeat in reverse order when feasible. Mark an interrupted pair separately, as in the [AC loss during Qwen4 prefill](runs/2026_12_23_coding/README.md#07190732--qwen4-reverse-order-and-ac-loss).
- Include the desktop in GPU memory figures. Keep the pressure guards, and report how far the request got before a stop. Avoid flushing system caches and preserve provisioned blobs.
- Record whether the prefix was fresh, restored or still resident. Separate first reasoning from first visible text. Release temporary performance holds and return the router to service.

[October battery and AC measurements](history.md#repeated-speed-probes)
illustrate how background work and thermal limits complicate comparisons.
