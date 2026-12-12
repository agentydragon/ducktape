"""Run Go tests that exercise Pod native supervision as PID 1."""

load("@io_bazel_rules_go//go:def.bzl", "go_test")
load("//agentplane/env/e2e:defs.bzl", "runtime_integration_test")

def pid1_go_test(name, srcs, embed, deps, git = False, size = "small", shard_count = None, **kwargs):
    binary = name + "_binary"
    go_test(
        name = binary,
        size = size,
        srcs = srcs,
        embed = embed,
        deps = deps,
        tags = ["manual"],
        **kwargs
    )
    runtime_integration_test(
        name = name,
        size = size,
        shard_count = shard_count,
        srcs = ["//agentplane/env/runtime/supervision/testing:pid1_go_test.py"],
        data = [":" + binary],
        env = {
            "PID1_GO_TEST_IMAGE": "agentplane.env.runtime.supervision.testing.git_tools" if git else "third_party.containers.debian_slim",
            "PID1_GO_TEST_RUNFILE": "$(rlocationpath :{})".format(binary),
            "PID1_GO_TEST_SHARDS": str(shard_count or 1),
        },
        main = "//agentplane/env/runtime/supervision/testing:pid1_go_test.py",
        deps = [
            "//:conftest",
            "//devinfra/oci:oci",
            "@rules_python//python/runfiles",
            "//testing:container_logs",
            "//testing:ryuk",
            "@pypi//pytest",
            "@pypi//pytest_bazel",
        ] + (["//agentplane/env/runtime/supervision/testing:git_tools"] if git else ["//third_party/containers:debian_slim"]),
    )
