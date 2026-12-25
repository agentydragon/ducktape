# Usage: jq --arg since UTC --arg until UTC -f summarize.jq snapshot.json
# Nearest-rank percentiles; seconds throughout. Workflow path, not dynamic run title.
def epoch: fromdateiso8601;
def stats:
  sort | if length == 0 then {n: 0} else
    {n: length, p50: .[((length * 0.50 | ceil) - 1)],
     p90: .[((length * 0.90 | ceil) - 1)], max: max, sum: add} end;
# Rank the same job creation cohort as the percentiles. A job already in
# progress when the window opens still contributes its overlap to occupancy.
def in_window: .created_at >= $since and .created_at <= $until;
. as $s |
($since | epoch) as $lo | ($until | epoch) as $hi |
($s.runs | map({key:(.id|tostring),value:.path}) | from_entries) as $paths |
[$s.jobs[] |
  (if (.runner_id // 0) > 0 and .started_at != null then (.started_at|epoch) else null end) as $start |
  (if $start != null and .completed_at != null then (.completed_at|epoch) else null end) as $end |
  {workflow: $paths[.run_id|tostring], name, html_url, status, created_at, steps,
   queue_seconds: (if $start != null and in_window then $start - (.created_at|epoch) else null end),
   runtime_seconds: (if $end != null and in_window then $end - $start else null end),
   overlap: (if $end != null and $end > $lo and $start < $hi and $end > $start then
     {start: ([$start,$lo]|max), end: ([$end,$hi]|min)} else null end)}
] as $jobs |
{
  window: {since:$since, until:$until}, collected_at:$s.collected_at,
  run_count: ($s.runs|length), job_count: ($jobs|length),
  workflows: [$jobs | group_by(.workflow)[] | {
    workflow: .[0].workflow, jobs:length,
    status: (group_by(.status)|map({key:.[0].status,value:length})|from_entries),
    queue: ([.[]|select(.queue_seconds != null)|.queue_seconds]|stats),
    runtime: ([.[]|select(.runtime_seconds != null)|.runtime_seconds]|stats),
    occupied_seconds_in_window: ([.[].overlap|select(.!=null)|.end - .start]|add // 0)
  }],
  # End-before-start ordering prevents adjacent jobs counting as overlap.
  occupancy: ([$jobs[].overlap|select(.!=null)|{t:.start,d:1},{t:.end,d:-1}] |
    sort_by(.t,.d) | reduce .[] as $e ({current:0,peak:0};
      .current += $e.d | .peak = ([.peak,.current]|max)) | {completed_job_peak:.peak}),
  longest_jobs: ([$jobs[]|select(.runtime_seconds != null)]|sort_by(-.runtime_seconds)|.[:15]|
    map({workflow,name,html_url,queue_seconds,runtime_seconds})),
  longest_queues: ([$jobs[]|select(.queue_seconds != null)]|sort_by(-.queue_seconds)|.[:15]|
    map({workflow,name,html_url,queue_seconds,runtime_seconds})),
  steps: ([$jobs[]|select(in_window)|. as $job|
    .steps[]|select(.status=="completed" and .conclusion!="skipped" and .started_at != null and .completed_at != null)|
    {workflow:$job.workflow,name,seconds:((.completed_at|epoch)-(.started_at|epoch))}] |
    group_by([.workflow,.name])|map({workflow:.[0].workflow,name:.[0].name,seconds:(map(.seconds)|stats)}))
}
