# difftree TODO

## Rendering

- Replace [tree grid](diff_tree.py) workarounds with Rich measurement and
  rendering hooks. [Progress bars](progress_bar.py) already supply both.
- Adapt indent (1–3 spaces) to terminal width, path collapsing and bars.
  Compact large counts (`+123k`). Offer color schemes and ASCII/Unicode trees.
- Explore proportional treemap view, interactive navigation (expand/collapse,
  vi keys, search) and highlighted diff pass-through below the summary.

## Input and configuration

- Show both names on renames at the destination (`new.py <- old.py`).
  [Parser](parser.py) retains one path per patch. Cover scope crossings and
  piped diffs before relying on `git diff -M --numstat`.
- Add `--top N`, `--min-percent PERCENT`, `--install-alias` and
  `~/.config/difftree/config.toml`.
- Profile diffs over 1,000 files.
