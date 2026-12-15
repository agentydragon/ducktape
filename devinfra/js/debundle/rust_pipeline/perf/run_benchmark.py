"""Select benchmark targets and replace this process with their Bazel invocation."""

import base64
import os
import shlex
import subprocess

# Cap every benchmark test process.
PRLIMIT = ("prlimit", f"--as={16 * 1024**3}", f"--fsize={512 * 1024**2}", "--")


def main() -> None:
    suite = os.environ.get("DEBUNDLE_BENCH_SUITE", "all")
    scopes = {"bench": "//devinfra/js/debundle/rust_pipeline/e2e/bench/...", "all": "//devinfra/js/debundle/..."}
    if suite not in scopes:
        raise SystemExit(f"unsupported benchmark suite: {suite}")
    flags = shlex.split(
        base64.b64decode(os.environ.get("DEBUNDLE_BENCH_ADDITIONAL_TEST_FLAGS_B64", ""), validate=True).decode()
    )
    # Query output includes manual targets; wildcard test expansion excludes them.
    targets = subprocess.check_output(
        ["bazelisk", "query", f'kind(".*_test rule", attr("tags", "bench", {scopes[suite]}))'], text=True
    ).splitlines()
    if not targets:
        raise SystemExit("benchmark query returned no tests")
    os.execvp(
        "bazelisk",
        [
            "bazelisk",
            "test",
            "--config=rbe",
            "--config=ci",
            "--remote_default_exec_properties=container-image=docker://" + os.environ["RBE_CONTAINER_IMAGE"],
            *flags,
            "-c",
            "opt",
            "--test_tag_filters=bench",
            "--nocache_test_results",
            "--remote_build_event_upload=all",
            "--invocation_id=" + os.environ["DEBUNDLE_BENCH_INVOCATION_ID"],
            "--build_metadata=TAG_debundle-bench=",
            "--build_metadata=TAG_suite=" + suite,
            "--run_under=" + shlex.join(PRLIMIT),
            *targets,
        ],
    )


if __name__ == "__main__":
    main()
