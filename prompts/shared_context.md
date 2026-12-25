# Code scan workflow

Find every instance in the target tree. Apply [house style](../STYLE.md) and the [parsimony goal](../x/goals/parsimony.md).

1. Run the prompt's mandatory discovery steps. From the repository root, `bb run //prompts/scans:<name>_bin -- <absolute-target-directory>` emits JSON on stdout and a summary on stderr. Check [traversal exclusions](scans/scan_runner.py).
2. Review every candidate in context. For noisy scans, check callers and legitimate exceptions. Read beyond matches where the tool misses variants. Report any coverage gaps.
3. Fix confirmed findings only. Preserve intentional behavior and explain non-obvious constraints beside the code. Check changed targets with Bazel, including the libraries for Ruff and mypy.

Before proposing changes, search for existing helpers, prefer raising when a getter can't do its job, and [check library types](scans/library_type_misuse.md) before casts or `hasattr`. For Pydantic models prefer `Model.model_validate` over `TypeAdapter`.
