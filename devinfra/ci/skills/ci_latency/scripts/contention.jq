# Read the same snapshot as summarize.jq. Retrospective completed-job lower bounds.
def epoch: fromdateiso8601;
def assigned: (.runner_id // 0) > 0 and .started_at != null;
# The timeline samples at since + 60*i. ceil gives the first sample at or after
# each endpoint, so the endpoint's own sample is excluded at the end.
def minute_indices($start; $stop; $origin; $count):
  range(([0, (($start - $origin) / 60 | ceil)] | max);
        ([$count, (($stop - $origin) / 60 | ceil)] | min));

def timeline($jobs; $origin; $until):
  ([(($until - $origin) / 60 | ceil), 0] | max) as $count |
  reduce (
    $jobs[] | select(assigned) |
    . as $job | (.started_at | epoch) as $start |
    (if .completed_at != null then
      minute_indices($start; (.completed_at | epoch); $origin; $count) |
      {index:., occupied:1, codeql:(if $job.workflow=="dynamic/github-code-scanning/codeql" then 1 else 0 end), bazel_waiting:[]}
     else empty end),
    (if (.name | endswith("Test & Build")) then
      minute_indices((.created_at | epoch); $start; $origin; $count) |
      {index:., occupied:0, codeql:0, bazel_waiting:[$job.html_url]}
     else empty end)
  ) as $sample (
    [range($count) | {at:($origin + 60 * . | todateiso8601), occupied:0, codeql:0, bazel_waiting:[]}];
    .[$sample.index] |= (
      .occupied += $sample.occupied |
      .codeql += $sample.codeql |
      .bazel_waiting += $sample.bazel_waiting
    )
  );

. as $s |
($s.runs | map({key:(.id|tostring),value:.path}) | from_entries) as $paths |
[$s.jobs[]|. + {workflow:$paths[.run_id|tostring]}] as $jobs |
{
  codeql_languages: ([$jobs[]|select(.workflow=="dynamic/github-code-scanning/codeql" and assigned and .completed_at != null and .created_at >= $since and .created_at <= $until)] |
    group_by(.name)|map({name:.[0].name,jobs:length,
      runner_seconds:([.[]|(.completed_at|epoch)-(.started_at|epoch)]|add)})),
  bazel_jobs: [$jobs[]|select(.name|endswith("Test & Build"))|
    select(assigned and .created_at >= $since and .created_at <= $until)|
    {html_url,status,conclusion,created_at,started_at,completed_at,
     queue_seconds:((.started_at|epoch)-(.created_at|epoch)),
     runtime_seconds:(if .completed_at then ((.completed_at|epoch)-(.started_at|epoch)) else null end)}],
  timeline: timeline($jobs; ($since|epoch); ($until|epoch))
}
