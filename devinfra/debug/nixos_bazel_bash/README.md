# NixOS Bazel compatibility issues

## Two substrates: NixOS host vs Nix-built container

Use [Bazel configuration](../../docs/bazel_configuration.md#shell-paths-and-trust)
for today's host, RBE and image contract. The [NixOS module](../../../nix/nixos/modules/bazel/default.nix)
installs the [system rc](../../../nix/nixos/modules/bazel/system.bazelrc).
The [execution smoke test](../../nixos_bazel_test/smoke_test.sh) exercises
the host and remote paths.

### Host failures from the original investigation

- **Missing `/bin/bash`.** Ruff's `run_shell` failed at `execvp`. The
  system rc selects `/run/current-system/sw/bin/bash` locally. envfs
  supplies FHS executables such as the RBE shell path on the client.
- **Missing `env`.** The Python bootstrap used `exec env PYTHONSAFEPATH=1`
  and failed in a Mypy action with an empty PATH. envfs alone could not
  resolve bare names. Keep host and test PATH scoped as in the system rc.
  Passing the host PATH to all actions leaks unavailable store paths to RBE.
- **Missing `/usr/bin/ld.gold`.** The BuildBuddy repository rule attempted
  to symlink `ar`, `ld` and `ld.gold` before action execution. If
  `Inconsistent filesystem operations` recurs during fetch, check the
  [pinned extension](../../../MODULE.bazel) for unconditional links and
  consider guarding them on existence. [Selecting LLD on workers](../../bazel/rbe.bazelrc)
  affects linking only.

The image had no NixOS activation, envfs or `/run/current-system/sw/bin`.
Copying the host rc would supply nonexistent paths. See
[the image helper](../../../nix/lib/nix-ld-image.nix) for the loader,
library and shell defaults.

## Issue 4: nix-ld and bash both need FILESYSTEM defaults, not environment variables

In the Nix-built Haku sandbox, tools worked interactively but failed
inside actions with `[nix-ld] FATAL: panicked … Posix(2)` or exit 127.
Bazel's `exec env -` exposed two defaults. nix-ld looked under
`/run/current-system/sw/share/nix-ld/lib/ld.so`. The stock nixpkgs Bash
fell back to `/no-such-path`.

**The decisive experiment.** Compile `int main(void){return 0;}` with
`-Wl,--dynamic-linker=/lib64/ld-linux-x86-64.so.2` and run it under `env -`:

|             | NixOS host (wyrm2) | Nix container, before | after |
| ----------- | ------------------ | --------------------- | ----- |
| `NIX_LD`    | **unset**          | set                   | set   |
| `env - ./t` | rc=0               | rc=134 (SIGABRT)      | rc=0  |

The nix-ld binary was identical throughout. NixOS provided the fallback
directory even when login variables were missing. The image needed
`nix-ld-libraries` there and `bashInteractiveFHS` as both `/bin/bash` and
`/bin/sh`. A `--shell_executable` wrapper missed the rules_python venv
rewriter's own shebang (`head: command not found`). Actions with
`use_default_shell_env = False` also bypassed `--action_env`.

The historical image used nixpkgs' patched Bazel for its extracted
`process-wrapper` and `linux-sandbox`. That bypassed the host Bazelisk
version pin. Check image revisions against `.bazelversion`.

**Dead ends, all measured**: `LD_LIBRARY_PATH` (Bazel doesn't pass it to `process-wrapper`);
`patchelf` on the helpers (install-base checksum, above); `/etc/ld.so.cache` (nixpkgs glibc
reads its cache from inside its own read-only store path, so ldconfig can't write one);
envfs (mounts `/usr/bin` and `/bin` only — it resolves _executable_ paths, never the ELF
interpreter, verified live on wyrm2).

The [retired Haku image](https://github.com/agentydragon/ducktape/tree/ca7333002/haku/x/sandbox_mcp/image)
passed 25 of 26 tests with these defaults. The remaining end-to-end case
needed a Docker socket.
