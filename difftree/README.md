# difftree

[CLI](cli.py) renders Git changes as a tree with progress bars. Nonempty
piped or redirected patches take precedence over diff arguments. Empty
input falls back to running `git diff`. Both accept ANSI-colored diffs.

```sh
git config pager.diff difftree
difftree --cached --sort alpha --columns tree,counts
```

[Rendering backlog](TODO.md) · [Syrupy snapshots](../devinfra/docs/syrupy_snapshots.md)
