# Scan Python comments and docstrings

@../shared_context.md

Apply [STYLE.md § Documentation](../../STYLE.md#documentation). Would deletion cost a reader a fact they need? Check callers too. Public API docs and MCP tool descriptions may be all a consumer sees.

## Required review

Run [the extractor](scan_comments.py) from the repository root with `target` set to the absolute directory under review.

```bash
bb run //prompts/scans:scan_comments_bin -- "$target"
```

Review every entry in `comments` by file and line, including inline and block comments. Read the source before deciding.

- The extractor splits at the first `#`, even inside a string. It skips shebangs and shows up to three lines on either side, omitting the line itself from the context.
- AST docstrings point to the definition (line 1 for modules), with up to ten lines after. Check parse failures separately. Unreadable and non-UTF-8 files can vanish from the results.

### Signature-only skeleton review

For large trees, optionally strip bodies and compare docstrings with signatures, decorators and annotations. Flag rephrased names, `Args` echoing parameter types or defaults, and `Returns` repeating the annotation. Verify each against the full body and contract.

## Decide in context

| Candidate                                                               | Action                                                                                                                                                  |
| ----------------------------------------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Section banner, paraphrase of the next line, repeated decorator or type | Delete. Prefer a descriptive name or named constant where code needs explanation.                                                                       |
| Renamed parameter, copied retry count, completed TODO                   | Verify against implementation and requirements. Drop the mirror. Preserve any unmet requirement.                                                        |
| Vague warning, hack or TODO                                             | Name the failure, consequence and remaining work. For a workaround, link the issue and state the [removal condition](../../STYLE.md#tombstones).        |
| Invariant or caller-visible behavior                                    | Keep preconditions, cross-field rules, ordering, mutation, caching, blocking I/O, complexity, exceptions and edge cases that the signature leaves open. |

For example, the default suffix is visible in the signature. The UTF-8 boundary matters to callers.

```python
def truncate_text(text: str, max_length: int, suffix: str = "...") -> str:
    """Insert the suffix at a UTF-8 character boundary."""
```

Review the diff for lost constraints and machine-readable directives. Keep each constraint beside the code it governs.

[PEP 8](https://peps.python.org/pep-0008/#comments) · [PEP 257](https://peps.python.org/pep-0257/) · [Google Python style](https://google.github.io/styleguide/pyguide.html#38-comments-and-docstrings) · [Code Complete](https://www.oreilly.com/library/view/code-complete-2nd/0735619670/) · [Commenting practices](https://stackoverflow.blog/2021/12/23/best-practices-for-writing-code-comments/)
