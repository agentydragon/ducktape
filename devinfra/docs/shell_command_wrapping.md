# Shell command wrapping

Ducktape's Claude Code integration uses Rust-backed `PATH` shims for selected tools,
not syscall-wide interception ([hook contract](../claude/claude_hook/SPEC.md)).

- **zsh `accept-line`** rewrites input at an interactive prompt before parsing.
  Naive prepending breaks pipes, redirects, and compound commands; robust rewriting
  needs a shell parser.
- **Bash `DEBUG` with `extdebug`** can skip the original command and evaluate a
  wrapper. `$BASH_COMMAND` is a flat string, so quoting, subshells, and compound
  commands are fragile. It covers only a Bash instance with the trap enabled.
- **Observation-only hooks:** zsh `preexec` and Bash `DEBUG` without `extdebug`
  observe commands but leave them running.
- **`PATH` shadowing** replaces selected executable names. Absolute paths bypass it;
  broad coverage needs a wrapper for each binary.
- **`LD_PRELOAD`** can rewrite calls routed through libc `execve`. Static binaries,
  setuid execution, and direct syscalls bypass or ignore it.
- **seccomp-BPF** filters syscalls by allowing, denying, or signaling; it cannot
  rewrite arguments.
- **eBPF syscall tracing** observes `execve` calls but cannot redirect their arguments.
- **`ptrace`** can rewrite `execve` arguments for traced processes; tracing and
  following children add overhead and control complexity.
- **Landlock, AppArmor, and SELinux** enforce execution policy; they do not wrap or
  redirect commands.

Use `accept-line` or `preexec` for prompt-level needs, `PATH` shims for named
commands, and `ptrace` when syscall-level argument rewriting is required. Each
only covers its shell, path or traced process tree.
