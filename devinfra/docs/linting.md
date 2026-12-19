# Linting and formatting

## Run pre-commit

Install the hooks from the repository root. Run the checks on a topic branch so
the protected-branch hook accepts it.

```bash
nix shell .#precommit -c pre-commit install
nix shell .#precommit -c pre-commit run --all-files
```

Inside the devshell, use `pre-commit run --files <paths>` to check changed files
or `pre-commit run buildifier --files path/to/BUILD.bazel` for one formatter.
Ruff, Prettier and Buildifier hooks can rewrite files. Stage the result and rerun.

## Configuration owners

- [.bazelrc](../../.bazelrc) enables build-time lint/typecheck aspects and their output groups;
  [linters.bzl](../lint/linters.bzl) owns the Ruff, mypy and ESLint integrations.
- [.pre-commit-config.yaml](../../.pre-commit-config.yaml) owns commit-time checks,
  formatters and file filters. `.#precommit` installs the common tools. Hooks can
  request a pinned flake package when matching files need it. Developer and agent
  profiles also preinstall those packages for offline use.
- [ruff.toml](../../ruff.toml), [mypy.ini](../../mypy.ini),
  [eslint.config.js](../../eslint.config.js) and [.prettierrc.cjs](../../.prettierrc.cjs)
  own each tool's rules. Do not add package-level Ruff or mypy configuration.

Bazel runs ESLint and mypy. Pre-commit runs Buildifier and Prettier from the Nix devshell.

A hook that runs `bazel` serializes pre-commit's parallel batches on the Bazel
client lock; `bazel run --script_path` writes a launcher that runs after Bazel
releases it.

## Bazel Aspect Configs

Lint runs by default on builds. The enabled aspects and failure policy are in
[.bazelrc](../../.bazelrc); use the repository's `bbr build` workflow.

`--config=nolint` drops the check output groups and disables **all** validation
actions, including validations unrelated to lint. Use it only where that is
intended, such as the [lockfile workflows](lockfiles.md).

## Exclusions

- The repository's staged-file hook reads attributes from
  [.gitattributes](../../.gitattributes), including `rules-lint-ignored` and
  `filename-conventions-ignored`. Use `filename-conventions-ignored=true`
  for paths that follow their own naming convention, such as `cluster/` and `tf/`.
- [.pre-commit-config.yaml](../../.pre-commit-config.yaml) filters which paths
  reach the hooks.
- [ruff.toml](../../ruff.toml) and [.prettierignore](../../.prettierignore) own
  the Ruff and Prettier exclusions. mypy and ESLint have their own filters in
  [mypy.ini](../../mypy.ini) and [eslint.config.js](../../eslint.config.js).

## CI boundaries

[Lint and syntax checks](../../.github/workflows/pre-commit.yml) checks changed files on
PRs and all files on pushes/manual runs. The same required job installs pinned
Ansible and Galaxy roles for Ansible changes, pushes, and manual runs, then
checks the top-level playbooks.
[bazel-ci.yml](../../.github/workflows/bazel-ci.yml) selects test/build targets;
builds use the default lint aspects. Full ansible-lint runs separately in
[ansible-lint.yml](../../.github/workflows/ansible-lint.yml), which installs
ansible-lint and the Galaxy roles and collections, then runs
[run-ansible-lint.sh](../../.github/scripts/run-ansible-lint.sh) (usable locally
after the same installs).

Terraform validation/linting also runs through `rules_tf`'s `tf_module` test
targets. Cluster structural validation is the `//cluster/validation:test_*`
Bazel suite, not a pre-commit hook. Cluster/Terraform hook scopes are defined in
[.pre-commit-config.yaml](../../.pre-commit-config.yaml).

## Go race instrumentation and publication

`.bazelrc` enables the rules_go race setting at the `build` command level, so
`bazel test` and the following `bazel build` retain the same global setting and
can reuse analysis. Go tests and standalone `go_library` targets inherit race
instrumentation. Each non-pure `go_binary` root that produces a normal
executable sets `race = "off"`; its linked Go dependencies use that mode too.
`pure = "on"` binaries and tests retain their no-cgo mode. Apply the same
`race = "off"` policy to new non-pure Go binaries, including test helpers and
generated Gazelle binaries. Publication reuses output digests only from the
build invocation; test verdicts come separately from the test invocation.
