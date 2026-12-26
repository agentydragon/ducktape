# Candidate properties

Prefer outcomes a critic can check objectively. Recheck candidates against
[STYLE.md](../../../STYLE.md) before adoption.

- Avoid repeating exception text in logs that already include `exc_info`.
- Check [test placement](../../../STYLE.md#testing). Allow the
  [required Bazel entry point](../../../AGENTS.md#testing).
- Prefer Hamcrest `has_item` for one item.
- Catch specific exceptions. Account for cleanup followed by re-raising.
- Consider `typing.Self` or postponed annotations for self-referential returns.
- Mark short Markdown headings like “Purpose” and “Core concepts” with heading
  syntax or bold.

## Lower priority

- Define concrete cases for duplication, current-state documentation and
  format-specific serialization. Generated vs handwritten ASCII art is hard
  to assess reliably.
- Keep LibCST, Semgrep and search-tool preferences in process guidance.

[Pytest fixtures](../python/pytest_standard_fixtures.md) and
[unused compatibility shims](../no_dead_code.md) already have definitions.
