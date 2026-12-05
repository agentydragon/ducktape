# GitHub branch cleanup

From a non-shallow checkout with `git` and authenticated `gh` in the devshell, review and confirm in one terminal session:

```sh
bb run //devinfra/x/branch_inventory:inventory_bin
```

The command inventories GitHub branches, then opens the candidates in the editor selected by `git var GIT_EDITOR`. Remove a line or comment it out with `#` to retain that branch. Save and exit to see the selected branches and explicitly confirm their deletion. Clear the list, exit the editor with an error, or decline the confirmation to cancel. Branch names and SHAs cannot be changed or added in the editor. Rows show whether the same-named local branch matches, has moved, or is checked out. The command writes an incremental results ledger to a temporary path and prints its location.

To generate a read-only preview for later use:

```sh
bb run //devinfra/x/branch_inventory:inventory_bin -- --output /path/to/preview.json
```

Use `--preview` without `--output` to print JSON to stdout. The `cleanup_candidates` array lists exact branch names, SHAs, reasons and matching closed PR links. The policy selects branch tips in the default branch's history and exact current tips of closed, unmerged PRs, including PRs targeting other branches. Default and protected branches and open PR heads are excluded. Closed PRs can contain unique work; include them because the owner has chosen this policy, not because their work is proven landed. The rest of the JSON inventories all heads, their comparison links and same-tip refs.

Review the exact candidates, remove any entries to retain from `cleanup_candidates`, and then apply that file:

```sh
bb run //devinfra/x/branch_inventory:inventory_bin -- --apply /path/to/preview.json --output /path/to/results.json
```

Apply selects only entries in the supplied preview. Before each batch, it rechecks the current default branch, the original reasons, protection, open PRs and live SHAs. It skips changed or missing refs. Each atomic push deletes up to 50 refs on GitHub with a separate `--force-with-lease` against each preview SHA, then checks which refs are absent. Use `--batch-size` to reduce the batch size. After a verified remote deletion, the tool also deletes a same-named local branch shown as matching in the preview if its SHA still matches and no worktree has it checked out. It protects the default branch, `main`, `master`, `devel` and `trunk`. The local deletion uses a compare-and-delete operation; it leaves other names, changed refs, branch-specific Git configuration and tags untouched. Previously saved previews without local cleanup information must be regenerated and reviewed.

During cleanup, the terminal shows a progress bar and the last deleted branch; redirected output receives one update per batch. The results file is updated throughout the run; a failed API call or push records an error and stops the run. An atomic push failure does not partially apply, but a lost connection can leave its outcome unknown; refresh the preview before retrying. The local worktree check and local ref deletion are separate operations, so do not concurrently check out a candidate while cleanup is running.

GitHub checks and the push are separate operations: a PR or protection rule can change after its check. The SHA lease prevents deleting a moved ref, but GitHub does not atomically combine it with PR and protection checks. Re-run the preview to review the current inventory after cleanup.

The tool fetches branch heads into a unique `refs/branch-inventory/<run>/` namespace in the existing repository, then removes those refs on exit. Preview leaves local branches, remote-tracking refs and `FETCH_HEAD` unchanged. A forced termination may leave the run’s temporary refs behind. A failed Git or GitHub query fails the preview. Use `--remote` to select a GitHub remote. `--patch-equivalence` adds a slower classification based on individual commits; patch-equivalent branches are **not** cleanup candidates on that evidence alone. PR history is paginated completely. Branch names and commit age do not qualify a branch for cleanup.
