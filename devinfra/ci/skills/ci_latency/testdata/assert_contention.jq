(.timeline | length==76 and .[0].at=="2026-09-09T20:00:15Z" and .[-1].at=="2026-09-09T21:15:15Z") and
([.timeline[] | select(.at=="2026-09-09T20:44:15Z")][0] |
  .occupied==20 and .codeql==12 and (.bazel_waiting | map(split("/")[-1]))==["102638083065"]) and
([.bazel_jobs[] | select(.html_url|endswith("102638083065"))][0] |
  .queue_seconds==177 and .runtime_seconds==89) and
([.bazel_jobs[] | select(.html_url|endswith("102645478845"))][0] |
  .queue_seconds==525 and .runtime_seconds==null) and
# An unfinished job contributes waiting time until its exact assignment sample.
([.timeline[] | select(.at=="2026-09-09T21:13:15Z")][0] |
  .occupied==0 and (.bazel_waiting | map(split("/")[-1]))==["102645478845"]) and
([.timeline[] | select(.at=="2026-09-09T21:14:15Z")][0] |
  .occupied==0 and .bazel_waiting==[])
