"""Python rule wrappers that auto-inject repo-root imports."""

load("@rules_python//python:defs.bzl", _py_binary = "py_binary", _py_library = "py_library", _py_test = "py_test")

def repo_imports():
    """Compute imports path to the repository root from the current package.

    Returns:
        A single-element list with the relative path to the repo root.
    """
    pkg = native.package_name()
    if not pkg:
        return ["."]
    depth = pkg.count("/") + 1
    return ["/".join([".."] * depth)]

def py_library(imports = None, **kwargs):
    """py_library with auto repo-root imports."""
    if imports == None:
        imports = repo_imports()
    _py_library(imports = imports, **kwargs)

def py_binary(imports = None, **kwargs):
    """py_binary with auto repo-root imports."""
    if imports == None:
        imports = repo_imports()
    _py_binary(imports = imports, **kwargs)

# The image name every `requires_docker` test's testcontainers starts. Tests preload the
# pinned Ryuk layout under this name from the testcontainers configuration. Testcontainers' own
# default (`testcontainers/ryuk:0.8.1`) is a tag nothing preloads, which the daemon pulls
# from Docker Hub.
RYUK_TAG = "testcontainers/ryuk:0.14.0"

def py_test(name, size = "small", requires_docker = False, uses_syrupy = False, tags = None, imports = None, args = None, deps = None, env = None, env_inherit = None, shard_count = None, **kwargs):
    """py_test with auto repo-root imports and sensible defaults.

    Args:
        name: Target name.
        size: Test size. Defaults to 'small' (60s timeout). A target that times out on RBE
            without doing 60s of work is hitting executor I/O latency rather than its own
            cost -- size that target 'medium' where it happens, and see
            devinfra/buildbuddy/debug/2026_08_rbe_small_test_timeouts.md before assuming the test is at fault.
        requires_docker: Whether this test needs Docker. If True, adds the
            "requires_docker" tag and sets RYUK_CONTAINER_IMAGE to RYUK_TAG.
        uses_syrupy: Whether this test uses syrupy snapshots. If True, wires
            the pytest plugin to export updated .ambr files to undeclared outputs.
        tags: Additional tags. Must not include "requires_docker" (use the parameter).
        imports: Python import paths. Defaults to repo root.
        args: Extra args passed to the test binary.
        deps: Test dependencies.
        env: Extra env vars.
        env_inherit: Extra env vars to inherit.
        shard_count: Split the test's cases across this many balanced Bazel shards.
            pytest-bazel assigns sorted node IDs round-robin after filtering.
            Loads devinfra/testing/sharding.py to reject filters that match no cases.
            Shard only tests whose per-case cost dominates their per-process setup --
            a suite that recompiles the same program in every shard pays that cost
            per shard instead of once.
        **kwargs: Passed through to py_test. Without an explicit main/main_module,
            a target-named source runs through pytest_bazel; custom entrypoints stay explicit.
    """
    if imports == None:
        imports = repo_imports()

    base_tags = tags or []
    if "requires_docker" in base_tags:
        fail("Use requires_docker parameter instead of 'requires_docker' tag in {}".format(name))

    base_env_inherit = list(env_inherit or [])
    base_args = list(args or [])
    base_deps = list(deps or [])

    # importlib: pytest imports test modules without inserting their directories into sys.path.
    # Prepend mode would put e.g. cluster/cdk8s on sys.path for a conftest there, letting
    # cluster/cdk8s/agentplane shadow the top-level agentplane package.
    # consider_namespace_packages: the repo has no __init__.py files, so without it pytest
    # registers empty stand-in parent modules (`haku`, `haku.console`) that hide the real
    # namespace packages spanning the main repo and external repos like @ducktape_haku.
    # Passed via the environment, not `args`: pydantic-settings classes with `cli_parse_args`
    # read sys.argv.
    env = {
        "PYTEST_ADDOPTS": "--import-mode=importlib -o consider_namespace_packages=true",
        # Existing Bazel filter commands use pytest -k substring matching.
        "PYTEST_BAZEL_EXACT_TEST_FILTER": "0",
        # Some Bazel targets run a test module supplied by another package.
        "PYTEST_BAZEL_SCOPE_COLLECTION_TO_PACKAGE": "0",
        # Preserve TEST_TMPDIR for fixtures whose Unix socket paths have a length limit.
        "PYTEST_BAZEL_KEEP_FAILED_TMP_PATH": "0",
    } | (env or {})
    if kwargs.get("main") == None and kwargs.get("main_module") == None:
        srcs = kwargs.get("srcs", [])
        if type(srcs) == "list":
            mains = [src for src in srcs if str(src).split(":")[-1].split("/")[-1] == name + ".py"]
            if len(mains) == 1:
                source = str(mains[0])
                if not (source.startswith("@") or source.startswith("//") or source.startswith(":")):
                    source = ":" + source

                # Keep collection paths out of sys.argv: application Settings can parse it
                # while pytest imports a test. Root discovery must start at the workspace
                # so its conftest chain and namespace packages are shared by every target.
                env["PYTEST_ADDOPTS"] += " --rootdir=. $(location %s)" % source
                kwargs["main_module"] = "pytest_bazel"
                pytest_dep = Label("@pypi//pytest_bazel")
                if pytest_dep not in [Label(str(dep)) for dep in base_deps]:
                    base_deps.append(pytest_dep)
    if requires_docker:
        base_tags = base_tags + ["requires_docker"]
        env = {"RYUK_CONTAINER_IMAGE": RYUK_TAG} | env
    if shard_count != None:
        base_args = base_args + ["-p", "devinfra.testing.sharding"]
        base_deps = base_deps + ["//devinfra/testing:sharding"]
        kwargs["shard_count"] = shard_count
    if uses_syrupy:
        base_args = base_args + ["-p", "devinfra.testing.syrupy_plugin"]
        base_deps = base_deps + ["//devinfra/testing:syrupy_plugin"]

    _py_test(
        name = name,
        size = size,
        tags = base_tags,
        imports = imports,
        args = base_args,
        deps = base_deps,
        env = env,
        env_inherit = base_env_inherit if base_env_inherit else None,
        **kwargs
    )
