# All twenty running jobs predate the window. Only later jobs can rank.
.occupancy.completed_job_peak==20 and
([.longest_jobs[].html_url[-12:]] == ["102641166641"]) and
(.longest_queues|length)==2 and
([.longest_queues[] | select(.html_url|endswith("102641166641"))][0] |
  .queue_seconds==298 and .runtime_seconds==89) and
([.longest_queues[] | select(.html_url|endswith("102645478845"))][0] |
  .queue_seconds==525 and .runtime_seconds==null)
