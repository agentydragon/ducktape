# workspace-gc cleanup experience

These are the gaps to close in the [current contract](SPEC.md).

- **Start with large candidates.** With `--prune`, remove large, easy-to-verify candidates first when available.
- **Keep independent work moving.** A busy workspace or a slow lookup should delay only the items that depend on it. Report anything skipped or left unresolved. Reuse scan results on repeat runs if that measurably helps and the results are still valid. Each deletion needs current evidence that it's safe.
- **Count omitted problems.** The final summary prints the first three problems. Say how many more are only in the log.
