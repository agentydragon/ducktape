# GitHub branch inventory

From a non-shallow checkout with `git` and authenticated `gh` in the devshell:

```sh
bb run //devinfra/branch_inventory:inventory_bin -- --pr-history --patch-equivalence --output /path/to/inventory.json
```

Omit `--patch-equivalence` for a faster scan, and use `--remote` to choose a GitHub remote. `--pr-history` fetches up to five recently updated PRs for each branch; older PRs may be omitted. The tool snapshots its branch heads into a temporary bare repository, sharing existing objects with the checkout. It does not fetch into the checkout, mutate its refs, or enumerate tags. It queries the selected repository for its default branch, protected branches and open PR heads. A failed Git or GitHub query fails the entire run.

The JSON contains every snapshotted head, its SHA, commit date, comparison link, open PR links and other heads with the exact same tip. Counts partition the inventory:

- `default`, `protected`, `open_pr`: retained by those criteria, in that precedence order.
- `ancestor_of_default`: the branch tip is in the default branch's Git history.
- `patch_equivalent`: with `--patch-equivalence`, every non-merge commit unique to the branch has a matching patch in default-branch history. Branches with unique merge commits are excluded; patch IDs ignore some whitespace and context differences.
- `merged_pr_exact_tip`, `closed_pr_exact_tip`: with `--pr-history`, a recent merged or closed PR targeted the default branch at this exact SHA. A merged PR may have been reverted later; a closed PR may contain unique work. These categories do not account for PRs outside the five most recently updated for each name.
- `review`: none of the preceding evidence applies. This includes squash merges and superseded, closed or unpublished work that requires further investigation.

These categories are evidence for review, not deletion decisions. PR, protection and Git queries are separate snapshots and may race with changes; before deleting anything, recheck the live SHA, default/protection and open PR state. Same-tip branches may themselves carry active work; preserve at least one suitable ref and check its consumers. A branch name, age, closed PR or absence of a PR does not establish that its work can be discarded.
