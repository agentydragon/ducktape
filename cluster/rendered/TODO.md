# Rendered manifests TODO

- **Preview branches outlive fast merges.** `rendered-manifests-cleanup.yml` deletes
  `rendered-pr/<n>` when the pull request closes. A render run still in flight then pushes the
  branch after the delete and nothing removes it. Observed 2026-12-30 on #29439: cleanup found
  no branch at 22:06:54 UTC and the render run pushed it by 22:07:43; #29348, #29397 and #29436
  leaked the same day. Candidates: a scheduled sweep of `rendered-pr/*` whose pull request is
  closed, or have `publish.py` skip a closed pull request.
