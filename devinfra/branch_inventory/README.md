# GitHub branch cleanup

From a non-shallow checkout with `git` and authenticated `gh` in the devshell, generate a preview:

```sh
bb run //devinfra/branch_inventory:inventory_bin -- --output /path/to/preview.json
```

To review and confirm in one terminal session without naming files:

```sh
bb run //devinfra/branch_inventory:inventory_bin -- --interactive
```

The command inventories branches, then opens the candidates in the editor selected by `git var GIT_EDITOR`. Remove a line or comment it out with `#` to retain that branch. Save and exit to see the selected branches and explicitly confirm their deletion. Clear the list, exit the editor with an error, or decline the confirmation to cancel. Branch names and SHAs cannot be changed or added in the editor. The command writes an incremental results ledger to a temporary path and prints its location.

The default command is read-only; without `--output`, it prints the JSON preview to stdout. Its `cleanup_candidates` array lists exact branch names, SHAs, reasons and matching closed PR links. The policy selects branch tips in the default branch's history and exact current tips of closed, unmerged PRs, including PRs targeting other branches. Default and protected branches and open PR heads are excluded. Closed PRs can contain unique work; include them because the owner has chosen this policy, not because their work is proven landed. The rest of the JSON inventories all heads, their comparison links and same-tip refs.

Review the exact candidates, remove any entries to retain from `cleanup_candidates`, and then apply that file:

```sh
bb run //devinfra/branch_inventory:inventory_bin -- --apply /path/to/preview.json --output /path/to/results.json
```

Apply selects only entries in the supplied preview. For each, it rechecks the current default branch, the original reason, protection, open PRs and live SHA. It skips changed or missing refs. The push deletes the exact ref with `--force-with-lease` against the preview SHA, then verifies it is absent. The results file is updated throughout the run; a failed API call or push records an error and stops the batch. A push error can be ambiguous, so check the live ref before retrying. The apply step does not delete tags.

GitHub checks and the push are separate operations: a PR or protection rule can change after its check. The SHA lease prevents deleting a moved ref, but GitHub does not atomically combine it with PR and protection checks. Re-run the preview to review the current inventory after cleanup.

The tool snapshots branch heads into a temporary bare repository, sharing existing objects with the checkout. It does not change local refs. A failed Git or GitHub query fails the preview. Use `--remote` to select a GitHub remote. `--patch-equivalence` adds a slower classification based on individual commits; patch-equivalent branches are **not** cleanup candidates on that evidence alone. PR history is paginated completely. Branch names and commit age do not qualify a branch for cleanup.
