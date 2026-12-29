from __future__ import annotations

import io
import subprocess

import pytest_bazel

from devinfra.precommit.kubeconform_retry import run_kubeconform


def _result(returncode: int, output: str) -> subprocess.CompletedProcess[str]:
    return subprocess.CompletedProcess(args=["kubeconform"], returncode=returncode, stdout=output)


def test_retries_public_catalog_download_then_passes() -> None:
    calls = []
    delays: list[float] = []
    stdout = io.StringIO()
    stderr = io.StringIO()

    def command_runner(*args: object, **kwargs: object) -> subprocess.CompletedProcess[str]:
        calls.append((args, kwargs))
        if len(calls) == 1:
            return _result(
                1,
                "failed downloading schema at "
                "https://raw.githubusercontent.com/datreeio/CRDs-catalog/main/example/widget_v1.json",
            )
        return _result(0, "all resources valid\n")

    exit_code = run_kubeconform(
        ["--strict", "cluster/generated/example.yaml"],
        command_runner=command_runner,
        sleep=delays.append,
        stdout=stdout,
        stderr=stderr,
    )

    assert exit_code == 0
    assert len(calls) == 2
    assert delays == [5]
    assert calls[0][0] == calls[1][0]
    assert calls[0][1] == {"check": False, "stdout": subprocess.PIPE, "stderr": subprocess.STDOUT, "text": True}
    assert stdout.getvalue() == "all resources valid\n"
    assert "passed after a public CRD catalog download retry" in stderr.getvalue()
    assert (
        "Kubeconform retryable schema download failure: failed downloading schema at "
        "https://raw.githubusercontent.com/datreeio/CRDs-catalog/main/example/widget_v1.json"
    ) in stderr.getvalue()


def test_retries_kubernetes_json_schema_download_then_passes() -> None:
    calls = []
    delays: list[float] = []

    def command_runner(*args: object, **kwargs: object) -> subprocess.CompletedProcess[str]:
        calls.append((args, kwargs))
        if len(calls) == 1:
            return _result(
                1,
                "failed downloading schema at "
                "https://raw.githubusercontent.com/yannh/kubernetes-json-schema/master/master-standalone/namespace-v1.json",
            )
        return _result(0, "")

    exit_code = run_kubeconform(
        ["cluster/k8s/agentplane-staging/agentplane-staging.k8s.yaml"],
        command_runner=command_runner,
        sleep=delays.append,
        stdout=io.StringIO(),
        stderr=io.StringIO(),
    )

    assert exit_code == 0
    assert len(calls) == 2
    assert delays == [5]


def test_does_not_retry_validation_failure() -> None:
    calls = []
    delays: list[float] = []
    stdout = io.StringIO()

    def command_runner(*args: object, **kwargs: object) -> subprocess.CompletedProcess[str]:
        calls.append((args, kwargs))
        return _result(1, "resource failed validation: missing required field\n")

    exit_code = run_kubeconform(
        ["cluster/generated/example.yaml"],
        command_runner=command_runner,
        sleep=delays.append,
        stdout=stdout,
        stderr=io.StringIO(),
    )

    assert exit_code == 1
    assert len(calls) == 1
    assert delays == []
    assert stdout.getvalue() == "resource failed validation: missing required field\n"


def test_does_not_retry_downloads_from_other_hosts() -> None:
    calls = []
    delays: list[float] = []
    stdout = io.StringIO()

    def command_runner(*args: object, **kwargs: object) -> subprocess.CompletedProcess[str]:
        calls.append((args, kwargs))
        return _result(1, "failed downloading schema at https://schemas.example.net/widget.json")

    exit_code = run_kubeconform(
        ["cluster/generated/example.yaml"],
        command_runner=command_runner,
        sleep=delays.append,
        stdout=stdout,
        stderr=io.StringIO(),
    )

    assert exit_code == 1
    assert len(calls) == 1
    assert delays == []
    assert "schemas.example.net" in stdout.getvalue()


def test_exhausted_download_retries_still_fail_with_final_output() -> None:
    calls = []
    delays: list[float] = []
    stdout = io.StringIO()
    stderr = io.StringIO()
    failure = (
        "failed downloading schema at "
        "https://raw.githubusercontent.com/datreeio/CRDs-catalog/main/example/widget_v1.json"
    )

    def command_runner(*args: object, **kwargs: object) -> subprocess.CompletedProcess[str]:
        calls.append((args, kwargs))
        return _result(1, failure)

    exit_code = run_kubeconform(
        ["cluster/generated/example.yaml"],
        command_runner=command_runner,
        sleep=delays.append,
        stdout=stdout,
        stderr=stderr,
    )

    assert exit_code == 1
    assert len(calls) == 3
    assert delays == [5, 20]
    assert stdout.getvalue() == failure
    assert stderr.getvalue().count("retrying in") == 2


def test_retry_does_not_mask_validation_failure_on_second_pass() -> None:
    outputs = iter(
        [
            _result(
                1,
                "failed downloading schema at "
                "https://raw.githubusercontent.com/datreeio/CRDs-catalog/main/example/widget_v1.json",
            ),
            _result(1, "resource failed validation: missing required field\n"),
        ]
    )
    calls = []
    stdout = io.StringIO()

    def command_runner(*args: object, **kwargs: object) -> subprocess.CompletedProcess[str]:
        calls.append((args, kwargs))
        return next(outputs)

    exit_code = run_kubeconform(
        ["cluster/generated/example.yaml"],
        command_runner=command_runner,
        sleep=lambda _: None,
        stdout=stdout,
        stderr=io.StringIO(),
    )

    assert exit_code == 1
    assert len(calls) == 2
    assert stdout.getvalue() == "resource failed validation: missing required field\n"


if __name__ == "__main__":
    pytest_bazel.main()
